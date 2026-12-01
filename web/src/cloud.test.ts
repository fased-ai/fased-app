import { describe, expect, it } from "vitest";
import {
  cloudTierLabel,
  formatFeeRateBps,
  formatHubPrice,
  formatHyperliquidTenthsBps,
  hubKindLabel,
} from "./cloud";

describe("cloud & hub formatters", () => {
  it("formats tier labels and transparent fee rates", () => {
    expect(cloudTierLabel("free")).toBe("Free Self-Hosted");
    expect(cloudTierLabel("wensat_staker")).toBe("WENSAT Staker");
    expect(cloudTierLabel("pro")).toBe("Pro");
    expect(cloudTierLabel("business")).toBe("Business");
    expect(formatFeeRateBps(20)).toBe("0.20%");
    expect(formatFeeRateBps(10)).toBe("0.10%");
    expect(formatFeeRateBps(0)).toBe("0%");
    expect(formatHyperliquidTenthsBps(30)).toBe("0.03%");
    expect(formatHyperliquidTenthsBps(15)).toBe("0.015%");
    expect(formatHyperliquidTenthsBps(0)).toBe("0%");
  });

  it("formats Hub package kinds and creator pricing", () => {
    expect(hubKindLabel("task_flow")).toBe("Visual Flow");
    expect(hubKindLabel("wen_curve")).toBe("WEN Curve");
    expect(hubKindLabel("fasedscript")).toBe("FasedScript");
    expect(formatHubPrice({})).toBe("Free");
    expect(formatHubPrice({ priceMonthlyUsd: 19, priceMonthlyFcod: 150 })).toBe(
      "$19/mo · 150 FCOD",
    );
  });
});
