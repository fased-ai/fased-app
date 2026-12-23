import { useMemo } from "react";

import { venueDisplayName } from "../../market-data";

import {
  strategyDisplayName,
  type SolanaTrigger,
  type TradeOrderPlan,
  type TradePaperFill,
} from "../../trade-engine";
import type { VenueHistoricalOrder, VenueUserFill } from "../../wallets";

import { sortDockRows, type SortDir } from "./pr5c2-helpers";

export function formatSizeWithDecimals(
  qty: number,
  szDecimals?: number,
): string {
  if (!Number.isFinite(qty)) return "0";
  const dec =
    typeof szDecimals === "number" && szDecimals >= 0
      ? Math.min(8, Math.floor(szDecimals))
      : qty >= 100
        ? 2
        : qty >= 1
          ? 4
          : 6;
  return qty.toFixed(dec).replace(/\.?0+$/, "") || "0";
}

export function useMemoFillRows(
  venueFills: readonly VenueUserFill[],
  paperFills: readonly TradePaperFill[],
  solanaFills: ReadonlyArray<{
    id: string;
    time: number;
    symbol: string;
    mint?: string;
    side: string;
    amountHuman: string;
    priceUsd?: number;
    feeUsd?: number;
    status: string;
    txSignature?: string;
  }>,
  sortCol: string,
  sortDir: SortDir,
  venueId = "hyperliquid",
  venueLabel = "Hyperliquid",
  solanaCluster?: string,
) {
  const solClusterQ = solanaCluster === "devnet" ? "?cluster=devnet" : "";
  const rows: Array<{
    key: string;
    time: number;
    venueId?: string;
    venueLabel: string;
    symbol: string;
    solMint?: string;
    dir: string;
    role?: "Maker" | "Taker";
    price: number;
    size: number;
    sizeLabel?: string;
    feeUsd: number;
    pnlUsd: number;
    txHref?: string;
  }> = [
    ...venueFills.map((f, idx) => ({
      key: `hf-${f.time}-${f.coin}-${idx}`,
      time: f.time,
      venueId,
      venueLabel,
      symbol: f.coin,
      dir: f.dir || f.side,
      role:
        typeof f.crossed === "boolean"
          ? ((f.crossed ? "Taker" : "Maker") as "Maker" | "Taker")
          : undefined,
      price: Number(f.px) || 0,
      size: Number(f.sz) || 0,
      feeUsd: Number(f.fee) || 0,
      pnlUsd: Number(f.closedPnl) || 0,
    })),
    ...paperFills.map((pf) => ({
      key: `pf-${pf.id}`,
      time: pf.createdAt,
      venueId: pf.venue,
      venueLabel: `Paper · ${venueDisplayName(pf.venue)}`,
      symbol: pf.symbol,
      dir: pf.side.toUpperCase(),
      role: (pf.liquidity === "maker" ? "Maker" : "Taker") as "Maker" | "Taker",
      price: pf.price,
      size: pf.quantity,
      feeUsd: pf.feeUsd,
      pnlUsd: pf.realizedPnlUsd,
    })),
    ...solanaFills.map((sf) => ({
      key: `sf-${sf.id}`,
      time: sf.time,
      venueId: "solana",
      venueLabel: `Solana (${sf.status})`,
      symbol: sf.symbol,
      solMint: sf.mint,
      dir: sf.side,
      role: "Taker" as const,
      price: sf.priceUsd ?? 0,
      size: Number(sf.amountHuman) || 0,
      sizeLabel: sf.amountHuman,
      feeUsd: sf.feeUsd ?? 0,
      pnlUsd: 0,
      txHref: sf.txSignature
        ? `https://solscan.io/tx/${encodeURIComponent(sf.txSignature)}${solClusterQ}`
        : undefined,
    })),
  ];
  if (sortCol === "default") {
    return sortDockRows(rows, (r) => r.time, "desc");
  }
  return sortDockRows(
    rows,
    (r) => {
      if (sortCol === "symbol") return r.symbol;
      if (sortCol === "price") return r.price;
      if (sortCol === "size") return r.size;
      if (sortCol === "fee") return r.feeUsd;
      if (sortCol === "pnl") return r.pnlUsd;
      return r.time;
    },
    sortDir,
  );
}

function classifyHistoricalOrderStatus(rawStatus: string): {
  label: string;
  tone: "pos" | "neg" | "muted";
} {
  const clean = (rawStatus || "").trim();
  const low = clean.toLowerCase();
  if (
    low === "filled" ||
    low === "executed" ||
    low === "completed" ||
    low === "triggered"
  ) {
    return {
      label: low === "triggered" ? "Triggered" : "Filled",
      tone: "pos",
    };
  }
  if (
    low.includes("reject") ||
    low === "failed" ||
    low === "killed" ||
    low === "margincanceled" ||
    low === "liquidatedcanceled"
  ) {
    return {
      label:
        low === "margincanceled"
          ? "Margin Cancel"
          : low === "killed"
            ? "Killed"
            : low === "failed"
              ? "Failed"
              : "Rejected",
      tone: "neg",
    };
  }
  if (low === "expired") {
    return { label: "Expired", tone: "muted" };
  }
  if (low.includes("cancel")) {
    return { label: "Cancelled", tone: "muted" };
  }
  return { label: clean || "Closed", tone: "muted" };
}

export function useMemoOrderHistoryRows(
  venueOrderHistory: readonly VenueHistoricalOrder[],
  allPlans: readonly TradeOrderPlan[],
  solanaTriggers: readonly SolanaTrigger[],
  sortCol: string,
  sortDir: SortDir,
  isSelectedVenueApi: boolean,
  venueId: string,
  venueLabel: string,
  szDecimalsBySymbol: ReadonlyMap<string, number>,
) {
  return useMemo(() => {
    const rows: Array<{
      key: string;
      time: number;
      venueId?: string;
      venueLabel: string;
      symbol: string;
      solMint?: string;
      side: "buy" | "sell";
      orderTypeLabel: string;
      reduceOnly?: boolean;
      price: number;
      filledSize: number;
      origSize: number;
      sizeDisplay: string;
      statusLabel: string;
      statusTone: "pos" | "neg" | "muted";
    }> = [];

    for (let idx = 0; idx < venueOrderHistory.length; idx++) {
      const o = venueOrderHistory[idx];
      const st = classifyHistoricalOrderStatus(o.status);
      const origSz = Number(o.origSz || o.sz || 0) || 0;
      const remSz = Number(o.sz || 0) || 0;
      const filledSz =
        st.tone === "pos" && origSz > 0 ? origSz : Math.max(0, origSz - remSz);
      const szDec = szDecimalsBySymbol.get((o.coin || "").trim().toUpperCase());
      const side: "buy" | "sell" =
        (o.side || "").toUpperCase() === "B" ||
        (o.side || "").toLowerCase() === "buy"
          ? "buy"
          : "sell";
      const limitPx = Number(o.limitPx || 0) || 0;
      const trigPx = Number(o.triggerPx || 0) || 0;
      const effPx = limitPx > 0 ? limitPx : trigPx;
      const typeParts = [
        o.orderType || (o.isTrigger ? "Trigger" : "Limit"),
        o.tif || "",
      ].filter(Boolean);
      rows.push({
        key: `vh-${o.oid || idx}-${o.statusTimestamp || o.timestamp}-${idx}`,
        time: o.statusTimestamp || o.timestamp || 0,
        venueId,
        venueLabel,
        symbol: o.coin,
        side,
        orderTypeLabel: typeParts.join(" · "),
        reduceOnly: Boolean(o.reduceOnly),
        price: effPx,
        filledSize: filledSz,
        origSize: origSz,
        sizeDisplay:
          origSz > 0
            ? `${formatSizeWithDecimals(filledSz, szDec)} / ${formatSizeWithDecimals(origSz, szDec)}`
            : "—",
        statusLabel: st.label,
        statusTone: st.tone,
      });
    }

    const activeStatuses = new Set(["active", "pending", "queued", "running"]);
    if (!isSelectedVenueApi) {
      for (const pl of allPlans) {
        const stLow = (pl.status || "").trim().toLowerCase();
        if (activeStatuses.has(stLow)) continue;
        const st = classifyHistoricalOrderStatus(pl.status);
        const effPx =
          pl.avgFillPrice && pl.avgFillPrice > 0
            ? pl.avgFillPrice
            : pl.entryPrice && pl.entryPrice > 0
              ? pl.entryPrice
              : pl.triggerPrice || 0;
        const origSz = pl.quantity || 0;
        const filledSz =
          pl.filledQty && pl.filledQty > 0
            ? pl.filledQty
            : st.tone === "pos"
              ? origSz
              : 0;
        const szDec = szDecimalsBySymbol.get(
          (pl.symbol || "").trim().toUpperCase(),
        );
        rows.push({
          key: `pl-${pl.id}`,
          time: pl.updatedAt || pl.createdAt || 0,
          venueId: pl.venue,
          venueLabel: pl.simulated
            ? `Paper · ${venueDisplayName(pl.venue)}`
            : venueDisplayName(pl.venue),
          symbol: pl.symbol,
          side: pl.side === "sell" ? "sell" : "buy",
          orderTypeLabel: strategyDisplayName(pl.strategy),
          reduceOnly: Boolean(pl.reduceOnly),
          price: effPx,
          filledSize: filledSz,
          origSize: origSz,
          sizeDisplay:
            origSz > 0
              ? `${formatSizeWithDecimals(filledSz, szDec)} / ${formatSizeWithDecimals(origSz, szDec)}`
              : "—",
          statusLabel: st.label,
          statusTone: st.tone,
        });
      }
    }

    const activeSolStatuses = new Set([
      "active",
      "waiting_entry",
      "armed_exit",
      "paused",
    ]);
    for (const tr of solanaTriggers) {
      const stLow = (tr.status || "").trim().toLowerCase();
      if (activeSolStatuses.has(stLow)) continue;
      const st = classifyHistoricalOrderStatus(tr.status);
      const px = tr.lastPriceUsd || tr.entryPriceUsd || tr.targetPriceUsd || 0;
      const amt = tr.amountHuman || "";
      rows.push({
        key: `st-${tr.id}`,
        time: tr.updatedAt || tr.createdAt || 0,
        venueId: "solana",
        venueLabel: "Solana",
        symbol:
          tr.outputSymbol && tr.inputSymbol
            ? `${tr.inputSymbol}→${tr.outputSymbol}`
            : tr.outputSymbol || tr.inputSymbol || "SOL",
        solMint: tr.trackMint || tr.outputMint || tr.inputMint,
        side:
          tr.inputSymbol === "SOL" ||
          tr.inputSymbol === "USDC" ||
          tr.inputSymbol === "USDT"
            ? "buy"
            : "sell",
        orderTypeLabel: tr.kind.toUpperCase().replace(/_/g, " "),
        price: px,
        filledSize: st.tone === "pos" ? Number(amt) || 0 : 0,
        origSize: Number(amt) || 0,
        sizeDisplay: amt || "—",
        statusLabel: st.label,
        statusTone: st.tone,
      });
    }

    if (sortCol === "default") {
      return sortDockRows(rows, (r) => r.time, "desc");
    }
    return sortDockRows(
      rows,
      (r) => {
        if (sortCol === "symbol") return r.symbol;
        if (sortCol === "side") return r.side;
        if (sortCol === "price") return r.price;
        if (sortCol === "size") return r.origSize;
        if (sortCol === "status") return r.statusLabel;
        return r.time;
      },
      sortDir,
    );
  }, [
    venueOrderHistory,
    allPlans,
    solanaTriggers,
    sortCol,
    sortDir,
    isSelectedVenueApi,
    venueId,
    venueLabel,
    szDecimalsBySymbol,
  ]);
}
