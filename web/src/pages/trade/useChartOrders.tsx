import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import { type SummaryRow } from "../../components/wallets/StepUpModal";
import { modifyHyperliquidOrder } from "../../wallets";
import {
  symbolOverlayKey,
  type ChartTileConfig,
  type PaperOrderPreview,
} from "../../market-data";
import {
  updatePaperPositionTPSL,
  updateSolanaTrigger,
  updateTradeOrderPrices,
} from "../../trade-engine";
import type { ChartLineModifyRequest } from "../../components/trade/FasedChartAdapter";
export function useChartOrders(
  session: TradeSession,
  tradeLayout: TradeLayout,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
) {
  async function handleApplyModifyLine(req: ChartLineModifyRequest) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      if (req.kind === "paper_position") {
        const orig = session.trade?.paperPositions?.find(
          (p) => p.id === req.id,
        );
        await updatePaperPositionTPSL(session.core, req.id, {
          ...(req.field === "stop"
            ? { stopPrice: req.newPrice }
            : orig?.stopPrice
              ? { stopPrice: orig.stopPrice }
              : {}),
          ...(req.field === "target"
            ? { targetPrice: req.newPrice }
            : orig?.targetPrice
              ? { targetPrice: orig.targetPrice }
              : {}),
        });
        session.setTradeNotice(`${session.t("TP/SL updated")}: ${req.symbol}`);
        await catalogs.refreshTrade();
        return;
      }
      if (req.kind === "trade_plan") {
        const orig = session.trade?.plans.find((p) => p.id === req.id);
        if (!orig) throw new Error(session.t("Order plan not found"));
        const field = req.field ?? (req.isTrigger ? "trigger" : "entry");
        const patch: {
          entryPrice?: number;
          triggerPrice?: number;
          stopPrice?: number;
          targetPrice?: number;
          trailingStopPrice?: number;
          gridLower?: number;
          gridUpper?: number;
        } = {};
        if (field === "trigger" || (field === "entry" && req.isTrigger)) {
          patch.triggerPrice = req.newPrice;
        } else if (field === "entry") {
          patch.entryPrice = req.newPrice;
        } else if (field === "stop") {
          patch.stopPrice = req.newPrice;
        } else if (field === "target") {
          patch.targetPrice = req.newPrice;
        } else if (field === "trailingStop") {
          patch.trailingStopPrice = req.newPrice;
        } else if (field === "gridLower") {
          patch.gridLower = req.newPrice;
        } else if (field === "gridUpper") {
          patch.gridUpper = req.newPrice;
        }
        await updateTradeOrderPrices(session.core, req.id, patch);
        session.setTradeNotice(
          `${session.t("Order modified")}: ${req.symbol}${req.dragLabel ? ` ${req.dragLabel}` : ""}`,
        );
        await catalogs.refreshTrade();
        return;
      }
      if (req.kind === "solana_trigger") {
        const orig = session.solanaTriggers.find((tr) => tr.id === req.id);
        if (!orig) throw new Error(session.t("Order plan not found"));
        const field = req.field ?? "entry";
        const supplyVal = req.supply ?? 0;
        const usdPx =
          req.priceMode === "mcap" && supplyVal > 0
            ? req.newPrice / supplyVal
            : req.newPrice;
        const patch: Partial<{
          targetPriceUsd: number;
          targetMarketCapUsd: number;
          takeProfitPriceUsd: number;
          stopLossPriceUsd: number;
        }> = {};
        if (field === "target") {
          patch.takeProfitPriceUsd = usdPx;
        } else if (field === "stop") {
          patch.stopLossPriceUsd = usdPx;
        } else if (orig.targetMode === "market_cap_usd") {
          if (req.priceMode === "mcap") {
            patch.targetMarketCapUsd = req.newPrice;
          } else if (supplyVal > 0) {
            patch.targetMarketCapUsd = req.newPrice * supplyVal;
          } else {
            patch.targetPriceUsd = req.newPrice;
          }
        } else {
          patch.targetPriceUsd = usdPx;
        }
        await updateSolanaTrigger(session.core, req.id, patch);
        session.setTradeNotice(
          `${session.t("Order modified")}: ${req.symbol}${req.dragLabel ? ` ${req.dragLabel}` : ""}`,
        );
        await catalogs.refreshTrade();
        return;
      }
      if (
        req.kind === "venue_order" &&
        session.selectedVenueAccount &&
        req.orderId
      ) {
        const acctId = session.selectedVenueAccount.id;
        const orderId = req.orderId;
        const summary: SummaryRow[] = [
          {
            label: session.t("Account"),
            value: session.selectedVenueAccount.name,
          },
          { label: session.t("Symbol"), value: req.symbol, mono: true },
          {
            label: session.t("Move"),
            value: `${req.oldPrice} → ${req.newPrice}`,
            mono: true,
          },
        ];
        await session.stepUp.runWithStepUp(
          session.activeVenueSignAction,
          acctId,
          async (stepUpToken) => {
            const tifRaw = (req.timeInForce || "").trim().toLowerCase();
            const tif: "Gtc" | "Ioc" | "Alo" =
              tifRaw === "alo" ? "Alo" : tifRaw === "ioc" ? "Ioc" : "Gtc";
            await modifyHyperliquidOrder(
              session.core,
              acctId,
              orderId,
              {
                symbol: req.symbol,
                side: req.side || "buy",
                price: req.newPrice,
                size: req.quantity,
                timeInForce: tif,
                reduceOnly: req.reduceOnly,
                ...(req.isTrigger ? { triggerPrice: req.newPrice } : {}),
                ...(req.triggerIsMarket !== undefined
                  ? { triggerIsMarket: req.triggerIsMarket }
                  : {}),
                ...(req.tpsl ? { tpsl: req.tpsl } : {}),
                ...(session.activeHlVault
                  ? { vaultAddress: session.activeHlVault }
                  : {}),
              },
              stepUpToken,
            );
            session.setTradeNotice(
              `${session.t("Order modified")} #${orderId}`,
            );
          },
          undefined,
          undefined,
          summary,
        );
        await tradeAccountData.refreshVenueAccountState(acctId);
        await catalogs.refreshTrade();
      }
    } catch (err) {
      if (session.selectedVenueAccount) {
        void tradeAccountData.refreshVenueAccountState(
          session.selectedVenueAccount.id,
        );
      }
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Modify failed"),
      );
      throw err;
    } finally {
      session.setTradeBusy(false);
    }
  }

  function addPaperOrder(tile: ChartTileConfig, ord: PaperOrderPreview) {
    const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
    tradeLayout.setConfig((prev) => {
      const curMap = prev.paperOrdersBySymbol ?? {};
      const nextList = [...(curMap[ovKey] ?? []), ord].slice(-16);
      return {
        ...prev,
        paperOrdersBySymbol: { ...curMap, [ovKey]: nextList },
      };
    });
  }

  return { handleApplyModifyLine, addPaperOrder };
}
