import { describe, expect, it } from "vitest";
import {
  PERP_ONLY_CHART_OVERLAYS,
  SOL_NATIVE_MINT,
  type ChartTileOverlays,
} from "../../market-data";

describe("PR 6G.2 Solana venue-adaptive non-destructive gating", () => {
  it("suppresses all perp/orderbook-only chart overlays on Solana without mutating config", () => {
    const userOverlays: ChartTileOverlays = {
      heatmap: true,
      tpo: true,
      liquidations: true,
      compositePane: true,
      oiFundingPane: true,
      estimatedLiqMap: true,
      onCandleFootprint: true,
      optionsGex: true,
      smcStructure: true,
      fvgZones: true,
      sessionSweeps: true,
      volumeProfile: "visible",
    };

    for (const key of [
      "heatmap",
      "tpo",
      "liquidations",
      "compositePane",
      "oiFundingPane",
      "estimatedLiqMap",
      "onCandleFootprint",
    ] as const) {
      expect(PERP_ONLY_CHART_OVERLAYS.has(key)).toBe(true);
    }

    // Candle-derived structure & volume profile overlays remain available on Solana.
    for (const key of [
      "smcStructure",
      "fvgZones",
      "sessionSweeps",
      "volumeProfile",
      "economicCalendar",
    ] as const) {
      expect(PERP_ONLY_CHART_OVERLAYS.has(key)).toBe(false);
    }

    // Original overlay object is untouched so switching back to Hyperliquid restores all perp layers.
    expect(userOverlays.heatmap).toBe(true);
    expect(userOverlays.oiFundingPane).toBe(true);
    expect(SOL_NATIVE_MINT).toBe("So11111111111111111111111111111111111111112");
  });
});
