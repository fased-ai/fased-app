import { describe, expect, it } from "vitest";
import {
  buildChartOrderPillItems,
  countVenueOrders,
  canSnapToBreakeven,
  collectOrderbookOwnItems,
  findVenuePositionTpSl,
  formatCompactOwnQty,
  formatDragTpSlTitle,
  layoutChartOrderPillTops,
  matchOrderbookRowOwnOrders,
} from "./trader-edge-helpers";
import type { TradeOrderPlan, TradePaperPosition } from "../../trade-engine";
import type { VenueOpenOrder, VenuePosition } from "../../wallets";

describe("trader-edge-helpers", () => {
  it("formats compact own quantities cleanly", () => {
    expect(formatCompactOwnQty(0.05)).toBe("0.05");
    expect(formatCompactOwnQty(1.25)).toBe("1.25");
    expect(formatCompactOwnQty(125.0)).toBe("125");
    expect(formatCompactOwnQty(14500)).toBe("14.5K");
    expect(formatCompactOwnQty(0)).toBe("");
  });

  it("collects and matches resting venue orders, trade plans, and paper TP/SL in orderbook rows", () => {
    const venueOrders: VenueOpenOrder[] = [
      {
        orderId: "101",
        venue: "hyperliquid",
        symbol: "BTC",
        side: "buy",
        price: 50000,
        quantity: 0.25,
        orderType: "Limit",
        status: "open",
        reduceOnly: false,
      },
      {
        orderId: "102",
        venue: "hyperliquid",
        symbol: "BTC",
        side: "sell",
        price: 52000,
        triggerPrice: 52000,
        quantity: 0.25,
        orderType: "Take Profit Market",
        status: "open",
        isTrigger: true,
        isPositionTpsl: true,
        reduceOnly: true,
      },
      {
        orderId: "103",
        venue: "hyperliquid",
        symbol: "BTC",
        side: "sell",
        price: 49000,
        triggerPrice: 49000,
        quantity: 0.25,
        orderType: "Stop Market",
        status: "open",
        isTrigger: true,
        isPositionTpsl: true,
        reduceOnly: true,
      },
      {
        orderId: "104",
        venue: "hyperliquid",
        symbol: "BTC",
        side: "buy",
        price: 49500,
        quantity: 0.1,
        orderType: "Limit",
        status: "open",
        reduceOnly: false,
      },
    ];
    const tradePlans: TradeOrderPlan[] = [
      {
        id: "plan-1",
        venue: "hyperliquid",
        symbol: "BTC",
        interval: "15m",
        mode: "manual",
        strategy: "limit",
        side: "buy",
        quantity: 0.5,
        filledQty: 0,
        entryPrice: 50000,
        unrealizedPnlUsd: 0,
        realizedPnlUsd: 0,
        status: "active",
        simulated: true,
        createdAt: 1,
        updatedAt: 1,
      },
    ];
    const paperPositions: TradePaperPosition[] = [
      {
        id: "pos-1",
        venue: "hyperliquid",
        symbol: "BTC",
        side: "buy",
        quantity: 0.4,
        entryPrice: 50500,
        markPrice: 50600,
        unrealizedPnlUsd: 40,
        realizedPnlUsd: 0,
        liquidationPrice: 45000,
        leverage: 5,
        marginMode: "cross",
        stopPrice: 49800,
        targetPrice: 51500,
        status: "open",
        openedAt: 1,
        updatedAt: 1,
      } as TradePaperPosition,
    ];
    const venuePositions: VenuePosition[] = [];

    const items = collectOrderbookOwnItems({
      venue: "hyperliquid",
      symbol: "BTC",
      paperPositions,
      venuePositions,
      venueOrders,
      tradePlans,
      pendingCancelIds: new Set(["104"]),
    });

    // Pending-cancel order 104 should be excluded.
    expect(items.some((i) => i.orderId === "104")).toBe(false);

    // 50000 row matches both venue order 101 (0.25) and trade plan plan-1 (0.5) => combined 0.75 +1
    const bidMatch = matchOrderbookRowOwnOrders(50000, 2, items, "bid");
    expect(bidMatch).not.toBeNull();
    expect(bidMatch?.hasRestingOrder).toBe(true);
    expect(bidMatch?.cancellableOrder?.orderId).toBe("101");
    expect(bidMatch?.cancellableOrder?.kind).toBe("venue_order");
    expect(bidMatch?.totalOrderQty).toBeCloseTo(0.75, 6);
    expect(bidMatch?.badgeLabel).toBe("LMT 0.75 +1");

    // 52000 row matches live TP trigger.
    const tpMatch = matchOrderbookRowOwnOrders(52000, 2, items, "ask");
    expect(tpMatch?.primary.tag).toBe("TP");
    expect(tpMatch?.badgeLabel).toBe("TP 0.25");
    expect(tpMatch?.cancellableOrder?.orderId).toBe("102");

    // 49800 row matches paper SL marker (non-cancellable).
    const paperSlMatch = matchOrderbookRowOwnOrders(49800, 2, items, "bid");
    expect(paperSlMatch?.primary.tag).toBe("SL");
    expect(paperSlMatch?.cancellableOrder).toBeNull();

    // 50500 row matches paper position entry.
    const posMatch = matchOrderbookRowOwnOrders(50500, 2, items, "bid");
    expect(posMatch?.primary.tag).toBe("POS");
    expect(posMatch?.hasRestingOrder).toBe(false);
    expect(posMatch?.badgeLabel).toBe("POS L 0.4");
  });

  it("extracts active venue TP/SL trigger prices for a symbol", () => {
    const res = findVenuePositionTpSl(
      [
        {
          orderId: "1",
          venue: "hyperliquid",
          symbol: "ETH",
          side: "sell",
          price: 3500,
          triggerPrice: 3500,
          quantity: 1,
          orderType: "Take Profit Market",
          status: "open",
          isTrigger: true,
        },
        {
          orderId: "2",
          venue: "hyperliquid",
          symbol: "ETH",
          side: "sell",
          price: 2900,
          triggerPrice: 2900,
          quantity: 1,
          orderType: "Stop Market",
          status: "open",
          isTrigger: true,
        },
      ],
      "hyperliquid",
      "ETH",
    );
    expect(res).toEqual({ tpPrice: 3500, slPrice: 2900 });
  });

  it("checks breakeven eligibility accurately", () => {
    expect(canSnapToBreakeven(50000, undefined)).toBe(true);
    expect(canSnapToBreakeven(50000, 49000)).toBe(true);
    expect(canSnapToBreakeven(50000, 50000)).toBe(false);
    expect(canSnapToBreakeven(50000, 50000.01)).toBe(false);
    expect(canSnapToBreakeven(0, 49000)).toBe(false);
    // Requires position to be in profit when live markPrice is provided.
    expect(
      canSnapToBreakeven(50000, 49000, { side: "buy", markPrice: 50500 }),
    ).toBe(true);
    expect(
      canSnapToBreakeven(50000, 49000, { side: "buy", markPrice: 50000 }),
    ).toBe(false);
    expect(
      canSnapToBreakeven(50000, 49000, { side: "buy", markPrice: 49500 }),
    ).toBe(false);
    expect(
      canSnapToBreakeven(50000, 51000, { side: "short", markPrice: 49200 }),
    ).toBe(true);
    expect(
      canSnapToBreakeven(50000, 51000, { side: "short", markPrice: 50200 }),
    ).toBe(false);
  });

  it("formats live drag TP/SL titles with projected $ PnL and R:R for long & short", () => {
    // Long: entry 100, SL 95 (risk $5/u), dragging TP to 115 (reward $15/u, 3.00R), qty 2 -> +$30.00 (3.00R)
    expect(
      formatDragTpSlTitle({
        kind: "tp",
        dragPrice: 115,
        entryPrice: 100,
        quantity: 2,
        positionSide: "long",
        oppositeBoundPrice: 95,
      }),
    ).toBe("TP +$30.00 (3.00R)");

    // Long: entry 100, TP 115, dragging SL to 95 -> -$10.00 (3.00R)
    expect(
      formatDragTpSlTitle({
        kind: "sl",
        dragPrice: 95,
        entryPrice: 100,
        quantity: 2,
        positionSide: "long",
        oppositeBoundPrice: 115,
      }),
    ).toBe("SL -$10.00 (3.00R)");

    // Short: entry 100, SL 105, dragging TP to 90, qty 5 -> +$50.00 (2.00R)
    expect(
      formatDragTpSlTitle({
        kind: "tp",
        dragPrice: 90,
        entryPrice: 100,
        quantity: 5,
        positionSide: "short",
        oppositeBoundPrice: 105,
      }),
    ).toBe("TP +$50.00 (2.00R)");

    // Without opposite bound: shows PnL only, no R:R
    expect(
      formatDragTpSlTitle({
        kind: "sl",
        dragPrice: 102,
        entryPrice: 100,
        quantity: 1,
        positionSide: "long",
      }),
    ).toBe("SL +$2.00");
  });

  it("formats compact quantities cleanly without JS floating-point noise", () => {
    expect(formatCompactOwnQty(0.0021200000000000004)).toBe("0.00212");
    expect(formatCompactOwnQty(0.00054)).toBe("0.00054");
    expect(formatCompactOwnQty(0.000052)).toBe("0.000052");
    expect(formatCompactOwnQty(1.5)).toBe("1.5");
  });

  it("builds short sleek draggable chart order pills across all order types", () => {
    const pills = buildChartOrderPillItems({
      venue: "hyperliquid",
      symbol: "BTC",
      isSpot: false,
      showOrders: true,
      showTpSl: true,
      refPrice: 48000,
      paperPositions: [],
      venueOrders: [],
      tradePlans: [
        {
          id: "pl-lmt-buy",
          venue: "hyperliquid",
          symbol: "BTC",
          interval: "5m",
          mode: "manual",
          strategy: "limit",
          side: "buy",
          quantity: 0.002,
          filledQty: 0,
          entryPrice: 47200,
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: true,
          createdAt: 1,
          updatedAt: 1,
        },
        {
          id: "pl-brk-buy",
          venue: "hyperliquid",
          symbol: "BTC",
          interval: "5m",
          mode: "manual",
          strategy: "bracket",
          side: "buy",
          quantity: 0.0021200000000000004,
          filledQty: 0,
          entryPrice: 47000,
          stopPrice: 46000,
          targetPrice: 49500,
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: true,
          createdAt: 1,
          updatedAt: 1,
        },
        {
          id: "pl-stop-mkt",
          venue: "hyperliquid",
          symbol: "BTC",
          interval: "5m",
          mode: "manual",
          strategy: "stop_market",
          side: "buy",
          quantity: 0.003,
          filledQty: 0,
          triggerPrice: 48900,
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: true,
          createdAt: 1,
          updatedAt: 1,
        },
        {
          id: "pl-stop-lmt",
          venue: "hyperliquid",
          symbol: "BTC",
          interval: "5m",
          mode: "manual",
          strategy: "stop_limit",
          side: "sell",
          quantity: 0.002,
          filledQty: 0,
          triggerPrice: 47500,
          entryPrice: 47450,
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: true,
          createdAt: 1,
          updatedAt: 1,
        },
        {
          id: "pl-grid",
          venue: "hyperliquid",
          symbol: "BTC",
          interval: "5m",
          mode: "manual",
          strategy: "grid",
          side: "buy",
          quantity: 0.004,
          filledQty: 0,
          gridLower: 46500,
          gridUpper: 49000,
          gridLevels: 5,
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: true,
          createdAt: 1,
          updatedAt: 1,
        },
        {
          id: "pl-trail",
          venue: "hyperliquid",
          symbol: "BTC",
          interval: "5m",
          mode: "manual",
          strategy: "trailing_pct",
          side: "sell",
          quantity: 0.002,
          filledQty: 0,
          trailingStopPrice: 47100,
          trailPercent: 2,
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: true,
          createdAt: 1,
          updatedAt: 1,
        },
      ],
    });
    expect(pills.map((p) => `${p.label} ${p.qtyText}`)).toEqual([
      "LMT L 0.002",
      "BRK L 0.00212",
      "TP 0.00212",
      "SL 0.00212",
      "STOP L 0.003",
      "STP LMT 0.002",
      "TRIG 0.002",
      "GRID HI 0.004",
      "GRID LO 0.004",
      "TRAIL 0.002",
    ]);
    expect(pills.every((p) => p.cancellable && p.draggable)).toBe(true);
  });

  it("classifies Lighter hyphenated take-profit/stop-loss, deduplicates clientOrderId, and normalizes _testnet venues", () => {
    const venueOrders = [
      {
        venue: "lighter",
        orderId: "562949938324784",
        clientOrderId: "111575074905443",
        symbol: "ETH",
        side: "buy",
        price: 1200,
        quantity: 0.02,
        orderType: "limit",
        status: "open",
      },
      {
        venue: "lighter",
        orderId: "562949938324900",
        symbol: "ETH",
        side: "sell",
        price: 1700,
        triggerPrice: 1700,
        quantity: 0.02,
        orderType: "take-profit",
        isTrigger: true,
        reduceOnly: true,
        status: "open",
      },
      {
        venue: "lighter",
        orderId: "562949938324901",
        symbol: "ETH",
        side: "sell",
        price: 1300,
        triggerPrice: 1300,
        quantity: 0.02,
        orderType: "stop-loss",
        isTrigger: true,
        reduceOnly: true,
        status: "open",
      },
    ];
    const tpSl = findVenuePositionTpSl(venueOrders, "lighter_testnet", "ETH");
    expect(tpSl).toEqual({ tpPrice: 1700, slPrice: 1300 });

    const pills = buildChartOrderPillItems({
      venue: "lighter_testnet",
      symbol: "ETH",
      isSpot: false,
      showOrders: true,
      showTpSl: true,
      refPrice: 1500,
      paperPositions: [],
      venueOrders,
      tradePlans: [
        {
          id: "plan-dup",
          venue: "lighter",
          symbol: "ETH",
          interval: "5m",
          mode: "manual",
          strategy: "limit",
          side: "buy",
          quantity: 0.02,
          filledQty: 0,
          entryPrice: 1200,
          venueOrderId: "111575074905443",
          unrealizedPnlUsd: 0,
          realizedPnlUsd: 0,
          status: "active",
          simulated: false,
          createdAt: 1,
          updatedAt: 1,
        },
      ],
    });
    expect(pills.map((p) => `${p.label} ${p.qtyText}`)).toEqual([
      "LMT L 0.02",
      "TP 0.02",
      "SL 0.02",
    ]);
    expect(pills.map((p) => p.tone)).toEqual(["long", "tp", "sl"]);
  });

  it("renders sleek Solana trigger pills (local_sovereign draggable, onchain_jupiter_v1 non-draggable, mcap fallback)", () => {
    const mint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263";
    const triggers = [
      {
        id: "st-local",
        walletId: "w1",
        walletHandle: "trader",
        engine: "local_sovereign" as const,
        kind: "otoco" as const,
        status: "active" as const,
        inputMint: "So11111111111111111111111111111111111111112",
        inputSymbol: "SOL",
        inputDecimals: 9,
        outputMint: mint,
        outputSymbol: "BONK",
        outputDecimals: 5,
        trackMint: mint,
        trackSymbol: "BONK",
        amountHuman: "1.5",
        slippageBps: 50,
        direction: "below" as const,
        targetMode: "price_usd" as const,
        targetPriceUsd: 0.00002,
        takeProfitPriceUsd: 0.00003,
        stopLossPriceUsd: 0.000015,
        createdAt: 1,
        updatedAt: 1,
      },
      {
        id: "st-jup",
        walletId: "w1",
        walletHandle: "trader",
        engine: "onchain_jupiter_v1" as const,
        kind: "limit" as const,
        status: "active" as const,
        inputMint: "So11111111111111111111111111111111111111112",
        inputSymbol: "SOL",
        inputDecimals: 9,
        outputMint: mint,
        outputSymbol: "BONK",
        outputDecimals: 5,
        trackMint: mint,
        trackSymbol: "BONK",
        amountHuman: "2",
        slippageBps: 50,
        direction: "above" as const,
        targetMode: "market_cap_usd" as const,
        targetMarketCapUsd: 2_000_000,
        createdAt: 1,
        updatedAt: 1,
      },
    ];

    const pillsPrice = buildChartOrderPillItems({
      venue: "solana",
      symbol: mint,
      isSpot: true,
      showOrders: true,
      showTpSl: true,
      refPrice: 0.000022,
      paperPositions: [],
      venueOrders: [],
      tradePlans: [],
      solanaTriggers: triggers,
      priceMode: "price",
      supply: 100_000_000_000,
    });
    expect(pillsPrice.map((p) => `${p.label} ${p.qtyText}`)).toEqual([
      "BRK B 1.5",
      "TP 1.5",
      "SL 1.5",
      "LMT S 2",
    ]);
    expect(pillsPrice.map((p) => p.draggable)).toEqual([
      true,
      true,
      true,
      false,
    ]);
    expect(pillsPrice.every((p) => p.cancellable)).toBe(true);
    expect(pillsPrice[3].price).toBeCloseTo(0.00002, 10);
  });

  it("stacks chart order pills above entry upward so TP never drops below entry or SL", () => {
    const tops = layoutChartOrderPillTops({
      entries: [
        { key: "lmt", rawY: 256, isDragging: false }, // lowest price -> below SL
        { key: "tp", rawY: 207, isDragging: false }, // highest price -> above entry (218)
        { key: "sl", rawY: 245, isDragging: false }, // mid-low -> below entry
      ],
      anchorY: 218,
      minTop: 28,
      maxTop: 320,
      gap: 22,
    });
    expect(tops.get("tp")).toBe(196);
    expect(tops.get("sl")).toBe(240);
    expect(tops.get("lmt")).toBe(262);
    expect(tops.get("tp")!).toBeLessThan(218);
    expect(tops.get("sl")!).toBeGreaterThan(218);
    expect(tops.get("lmt")!).toBeGreaterThan(tops.get("sl")!);
  });
});

it("counts a venue order once before and after client ID reconciliation", () => {
  const orders = [
    { orderId: "9001", clientOrderId: "123" },
  ] as VenueOpenOrder[];
  for (const venueOrderId of ["123", "9001"]) {
    const plans = [
      { status: "active", accountId: "venue:lt", venueOrderId },
      { status: "pending", accountId: "venue:lt" },
      { status: "active", accountId: "venue:other" },
      { status: "active", simulated: true, accountId: "venue:lt" },
    ] as TradeOrderPlan[];
    expect(countVenueOrders("venue:lt", orders, plans)).toBe(2);
  }
});
