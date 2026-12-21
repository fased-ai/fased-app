import { describe, expect, it } from "vitest";
import { formatHubPrice, hubKindLabel } from "./hub-library";

describe("Hub metadata", () => {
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
