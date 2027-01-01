import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { livePriceStore } from "../../live-price-store";
import { TradeHeaderBar } from "./TradeHeaderBar";

vi.mock("../../live-price-store", async (original) => {
  const mod = await original<typeof import("../../live-price-store")>();
  return {
    ...mod,
    useLivePrice: () => mod.livePriceStore.getEntry("lighter", "BTC"),
  };
});
afterEach(() => {
  livePriceStore.reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function age() {
  const html = renderToStaticMarkup(
    createElement(TradeHeaderBar, {
      t: (key: string) => (key === "Offline" ? "Офлайн" : key),
      activeTile: { venue: "lighter", symbol: "BTC" } as NonNullable<
        Parameters<typeof TradeHeaderBar>[0]["activeTile"]
      >,
      feedsActive: true,
      feedsBusy: false,
      killSwitchActive: false,
      tradeBusy: false,
      coreReady: true,
      onToggleFeeds: vi.fn(),
      onToggleKill: vi.fn(),
    }),
  );
  const badge = html.match(
    /<span[^>]*data-testid="trade-price-age"[^>]*>[^<]*<\/span>/,
  )?.[0];
  expect(badge).toBeDefined();
  return badge!;
}

it("keeps source age through offline recovery and updates unchanged mids without notifying price subscribers", () => {
  vi.useFakeTimers();
  const now = 1800000000000;
  vi.setSystemTime(now);
  expect(age()).toContain('data-clock="unknown"');
  const draw = vi.fn();
  const off = livePriceStore.subscribeKey("lighter", "BTC", draw);
  livePriceStore.applyAllMids("lighter", { BTC: 100 }, now - 12000);
  expect(age()).toContain('data-clock="source"');
  expect(age()).toContain("12");
  vi.stubGlobal("navigator", { onLine: false });
  expect(age()).toContain("Офлайн");
  vi.setSystemTime(now + 2000);
  vi.stubGlobal("navigator", { onLine: true });
  expect(age()).not.toContain("Офлайн");
  expect(age()).toContain("14");
  livePriceStore.applyAllMids("lighter", { BTC: 100 }, now);
  livePriceStore.applyAllMids("lighter", { BTC: 99 }, now - 1000);
  expect(age()).toContain("2");
  expect(draw).toHaveBeenCalledTimes(1);
  off();
});
it("labels client receipts separately and never labels future timestamps fresh", () => {
  vi.useFakeTimers();
  vi.setSystemTime(1800000000000);
  livePriceStore.updatePrice("lighter", "BTC", 100, { source: "book" });
  vi.advanceTimersByTime(6000);
  expect(age()).toContain('data-clock="receipt"');
  expect(age()).toContain("6");
  livePriceStore.updatePrice("lighter", "BTC", 100, { source: "book" });
  expect(age()).toContain("0");
  livePriceStore.applyAllMids("lighter", { BTC: 100 }, Date.now() + 1000);
  expect(age()).toContain('data-clock="unknown"');
});

it("protects an unchanged streamed observation from a delayed instrument seed", () => {
  vi.useFakeTimers();
  const now = 1800000000000;
  vi.setSystemTime(now - 20000);
  livePriceStore.updatePrice("lighter", "BTC", 100, { source: "rest" });
  vi.setSystemTime(now);
  livePriceStore.applyAllMids("lighter", { BTC: 100 }, now - 3000);
  livePriceStore.updatePrice("lighter", "BTC", 90, {
    source: "rest",
    volume24hUsd: 400,
  });
  expect(livePriceStore.getPrice("lighter", "BTC")).toBe(100);
  expect(age()).toContain('data-clock="source"');
  expect(age()).toContain("3");
});
