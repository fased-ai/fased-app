import { describe, expect, it } from "vitest";
import {
  DEFAULT_RIGHT_DOCK_STATE,
  TRADFI_INDICES_PRESETS,
  isFavoriteMarket,
  loadFavoriteMarkets,
  loadRightDockState,
  saveFavoriteMarkets,
  saveRightDockState,
  sortDockRows,
  toggleFavoriteMarket,
} from "./pr5c2-helpers";

function makeMemoryStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    getItem(key: string) {
      return map.has(key) ? (map.get(key) ?? null) : null;
    },
    setItem(key: string, val: string) {
      map.set(key, val);
    },
  };
}

describe("PR 5C.2 terminal helpers", () => {
  it("persists and loads right-dock active tab and open state", () => {
    const store = makeMemoryStorage();
    expect(loadRightDockState(store)).toEqual(DEFAULT_RIGHT_DOCK_STATE);

    saveRightDockState({ tab: "copilot", open: false }, store);
    expect(loadRightDockState(store)).toEqual({ tab: "copilot", open: false });

    store.setItem("fased.trade.rightDock.v1", "{bad-json");
    expect(loadRightDockState(store)).toEqual(DEFAULT_RIGHT_DOCK_STATE);

    store.setItem(
      "fased.trade.rightDock.v1",
      JSON.stringify({ tab: "nonexistent", open: true }),
    );
    expect(loadRightDockState(store)).toEqual({ tab: "trade", open: true });
  });

  it("toggles, deduplicates, and persists favorite markets", () => {
    const store = makeMemoryStorage();
    expect(loadFavoriteMarkets(store)).toEqual([]);

    const added = toggleFavoriteMarket(
      [],
      { venue: "hyperliquid", symbol: "BTC", coinId: "BTC", label: "BTC-USDC" },
      store,
    );
    expect(added).toHaveLength(1);
    expect(isFavoriteMarket(added, "hyperliquid", "btc")).toBe(true);

    const withSol = toggleFavoriteMarket(
      added,
      {
        venue: "solana",
        symbol: "So11111111111111111111111111111111111111112",
        label: "SOL",
      },
      store,
    );
    expect(withSol).toHaveLength(2);

    const removed = toggleFavoriteMarket(
      withSol,
      { venue: "hyperliquid", symbol: "btc" },
      store,
    );
    expect(removed).toHaveLength(1);
    expect(isFavoriteMarket(removed, "hyperliquid", "BTC")).toBe(false);
    expect(
      isFavoriteMarket(
        removed,
        "solana",
        "So11111111111111111111111111111111111111112",
      ),
    ).toBe(true);

    saveFavoriteMarkets([], store);
    expect(loadFavoriteMarkets(store)).toEqual([]);
  });

  it("includes TradFi and macro indices presets", () => {
    const symbols = TRADFI_INDICES_PRESETS.map((p) => p.symbol);
    expect(symbols).toContain("xyz:SP500");
    expect(symbols).toContain("xyz:XYZ100");
    expect(symbols).toContain("DTWEXBGS");
    expect(symbols).toContain("xyz:GOLD");
  });

  it("sorts bottom-dock rows deterministically ascending and descending", () => {
    const rows = [
      { sym: "SOL", val: 50 },
      { sym: "BTC", val: 300 },
      { sym: "ETH", val: 120 },
    ];
    expect(sortDockRows(rows, (r) => r.sym, "asc").map((r) => r.sym)).toEqual([
      "BTC",
      "ETH",
      "SOL",
    ]);
    expect(sortDockRows(rows, (r) => r.val, "desc").map((r) => r.sym)).toEqual([
      "BTC",
      "ETH",
      "SOL",
    ]);
    expect(sortDockRows(rows, (r) => r.val, "asc").map((r) => r.sym)).toEqual([
      "SOL",
      "ETH",
      "BTC",
    ]);
  });
});
