import { describe, expect, it } from "vitest";
import {
  DEFAULT_LAYER_APPEARANCE,
  getLayerStyle,
  resetLayerStyle,
  setLayerStyle,
} from "./layer-styles";
import { referenceOverlayPresetsFor } from "./reference-overlays";

describe("layer-styles", () => {
  it("persists, clamps, and resets per-layer chart appearance", () => {
    resetLayerStyle("smcStructure");
    expect(getLayerStyle("smcStructure")).toEqual(DEFAULT_LAYER_APPEARANCE);

    const updated = setLayerStyle("smcStructure", {
      color: "#38BDF8",
      opacity: 0.05,
      showLabels: false,
    });
    expect(updated.color).toBe("#38BDF8");
    expect(updated.opacity).toBe(0.2);
    expect(updated.showLabels).toBe(false);
    expect(getLayerStyle("smcStructure")).toEqual(updated);

    resetLayerStyle("smcStructure");
    expect(getLayerStyle("smcStructure")).toEqual(DEFAULT_LAYER_APPEARANCE);

    const volumeUpdated = setLayerStyle("volumeProfile", {
      color: "#A78BFA",
      opacity: 0.75,
      showLabels: false,
    });
    expect(volumeUpdated).toEqual({
      color: "#A78BFA",
      opacity: 0.75,
      showLabels: false,
    });
    resetLayerStyle("volumeProfile");
    expect(getLayerStyle("volumeProfile")).toEqual(DEFAULT_LAYER_APPEARANCE);
  });

  it("offers cross-market Compare benchmarks (crypto + macro + spot) beyond BTC-only", () => {
    const btcPresets = referenceOverlayPresetsFor("hyperliquid", "BTC");
    expect(btcPresets.some((p) => p.symbol === "ETH")).toBe(true);
    expect(btcPresets.some((p) => p.symbol === "SOL")).toBe(true);
    expect(btcPresets.some((p) => p.symbol === "SPX")).toBe(true);
    expect(btcPresets.some((p) => p.symbol === "DXY")).toBe(true);
    expect(btcPresets.some((p) => p.symbol === "XAU")).toBe(true);
    expect(
      btcPresets.some((p) => p.venue === "binance" && p.symbol === "BTCUSDT"),
    ).toBe(true);
  });
});
