import { describe, expect, it, vi } from "vitest";
import {
  cleanDisplayTicker,
  isLiveTradableVenue,
  isPaperReferenceVenue,
  venueMatchesScope,
} from "./unified-markets";

describe("unified-markets helpers", () => {
  it("strips HIP-3 xyz: and contract suffixes cleanly", () => {
    expect(cleanDisplayTicker("xyz:SP500")).toBe("SP500");
    expect(cleanDisplayTicker("xyz:NVDA")).toBe("NVDA");
    expect(cleanDisplayTicker("xyz:GOLD")).toBe("GOLD");
    expect(cleanDisplayTicker("xyz:CL")).toBe("USOIL");
    expect(cleanDisplayTicker("xyz:XYZ100")).toBe("NDQ100");
    expect(cleanDisplayTicker("xyz:BRENTOIL")).toBe("BRENT");
    expect(cleanDisplayTicker("BTC-PERP")).toBe("BTC");
    expect(cleanDisplayTicker("ETH-USDC")).toBe("ETH");
    expect(cleanDisplayTicker("SOL/USDC")).toBe("SOL");
    expect(cleanDisplayTicker("kPEPE")).toBe("kPEPE");
    expect(cleanDisplayTicker("xyz:SP500", "xyz:SP500")).toBe("SP500");
  });

  it("classifies live tradable vs paper/reference venues", () => {
    expect(isLiveTradableVenue("hyperliquid")).toBe(true);
    expect(isLiveTradableVenue("lighter")).toBe(true);
    expect(isLiveTradableVenue("solana")).toBe(true);
    expect(isLiveTradableVenue("binance")).toBe(false);
    expect(isPaperReferenceVenue("binance")).toBe(true);
    expect(isPaperReferenceVenue("yahoo")).toBe(true);
    expect(isPaperReferenceVenue("hyperliquid")).toBe(false);
  });

  it("matches venue scopes accurately", () => {
    expect(venueMatchesScope("hyperliquid", "all")).toBe(true);
    expect(venueMatchesScope("hyperliquid", "hyperliquid")).toBe(true);
    expect(venueMatchesScope("lighter", "hyperliquid")).toBe(false);
    expect(venueMatchesScope("lighter", "lighter")).toBe(true);
    expect(venueMatchesScope("solana", "solana")).toBe(true);
    expect(venueMatchesScope("binance", "paper")).toBe(true);
    expect(venueMatchesScope("yahoo", "paper")).toBe(true);
    expect(venueMatchesScope("hyperliquid", "paper")).toBe(false);
  });
});

describe("workspace refresh ownership", () => {
  const result = (...symbols: string[]) => ({
    watchlists: [
      { items: symbols.map((symbol) => ({ venue: "solana", symbol })) },
    ],
  });
  function source(read: () => Promise<unknown>) {
    return {
      mode: "ready",
      streamGet: async () => {},
      request: <T>() => read() as Promise<T>,
    };
  }
  it("keeps case-sensitive mints distinct and saved empty lists empty", async () => {
    const { loadSharedWatchlistItems: load } =
      await import("./unified-markets");
    const saved = await load(
      source(async () => result("AbC", "abc", "AbC")),
      { force: true },
    );
    expect.soft(saved.items.map((i) => i.symbol)).toEqual(["AbC", "abc"]);
    const empty = await load(
      source(async () => result()),
      { force: true },
    );
    expect(empty.hasUserSaved).toBe(true);
    expect(empty.items).toEqual([]);
  });
  it("discards late watchlist replies and separates clients", async () => {
    const {
      loadSharedWatchlistItems: load,
      invalidateUnifiedWatchlists: invalidate,
    } = await import("./unified-markets");
    let release!: (v: unknown) => void;
    const old = new Promise((resolve) => {
      release = resolve;
    });
    let reads = 0;
    const a = source(async () => (++reads === 1 ? old : result("new")));
    const first = load(a, { force: true });
    invalidate();
    const second = load(a);
    release(result("old"));
    await first.catch(() => {});
    expect.soft((await second).items[0].symbol).toBe("new");
    expect.soft((await load(a)).items[0].symbol).toBe("new");
    expect(
      (await load(source(async () => result("other")))).items[0].symbol,
    ).toBe("other");
  });
  it("detaches cancelled observers without discarding the remaining pane", async () => {
    const { loadSharedWatchlistItems: load } =
      await import("./unified-markets");
    let release!: (v: unknown) => void;
    const pending = new Promise((resolve) => {
      release = resolve;
    });
    let calls = 0;
    const a = source(() => {
      calls++;
      return pending;
    });
    const observer = new AbortController();
    const abandoned = load(a, { force: true, signal: observer.signal });
    const remaining = load(a);
    observer.abort();
    release(result("active"));
    await expect(abandoned).rejects.toMatchObject({ name: "AbortError" });
    expect((await remaining).items[0].symbol).toBe("active");
    expect(calls).toBe(1);
  });

  it("keeps client catalogs and screener snapshots separate", async () => {
    const { fetchInstruments, fetchScreenerHeatmap } =
      await import("./market-data");
    for (const symbol of ["first", "second"]) {
      const a = source(async () => ({
        instruments: [{ venue: "lighter", symbol, markPrice: 2 }],
        source: symbol,
      }));
      expect
        .soft((await fetchInstruments(a, "lighter"))[0].symbol)
        .toBe(symbol);
      expect.soft((await fetchScreenerHeatmap(a)).source).toBe(symbol);
    }
  });
  it("aborts the last instrument reader and prevents stale publication", async () => {
    const { fetchInstruments } = await import("./market-data");
    let release!: (v: unknown) => void;
    const pending = new Promise((resolve) => {
      release = resolve;
    });
    let reads = 0;
    const client = source(async () =>
      ++reads === 1
        ? pending
        : { instruments: [{ venue: "hyperliquid", symbol: "current" }] },
    );
    const observer = new AbortController();
    const first = fetchInstruments(client, "hyperliquid", observer.signal);
    observer.abort();
    const second = fetchInstruments(client, "hyperliquid");
    release({ instruments: [{ venue: "hyperliquid", symbol: "old" }] });
    await expect.soft(first).rejects.toMatchObject({ name: "AbortError" });
    expect((await second)[0].symbol).toBe("current");
  });
});

it("publishes a shared venue catalog only once for News and Trade", async () => {
  const { livePriceStore } = await import("./live-price-store");
  const { fetchInstruments } = await import("./market-data");
  const { loadUnifiedMarketSnapshot } = await import("./unified-markets");
  const seed = vi.spyOn(livePriceStore, "seedInstruments");
  let catalogs = 0;
  const client = {
    mode: "ready",
    streamGet: async () => {},
    request: async <T>(route: string) => {
      if (route === "data-plugins")
        return {
          plugins: [
            {
              category: "exchanges",
              id: "lighter",
              enabled: true,
              supportsFeed: true,
            },
          ],
        } as T;
      catalogs++;
      return {
        instruments: [{ venue: "lighter", symbol: "BTC", markPrice: 10 }],
      } as T;
    },
  };
  try {
    const [news, trade] = await Promise.all([
      loadUnifiedMarketSnapshot(client),
      fetchInstruments(client, "lighter"),
    ]);
    expect(news.instruments).toEqual(trade);
    expect(catalogs).toBe(1);
    expect(seed).toHaveBeenCalledTimes(1);
  } finally {
    seed.mockRestore();
  }
});

it("releases the transport when the last display leaves", async () => {
  const { fetchScreenerHeatmap } = await import("./market-data");
  const upstream: AbortSignal[] = [];
  const client = {
    mode: "ready",
    streamGet: async () => {},
    request: <T>(
      _route: string,
      _method?: string,
      _body?: unknown,
      signal?: AbortSignal,
    ) =>
      new Promise<T>((_, reject) => {
        if (!signal) throw Error("missing transport signal");
        upstream.push(signal);
        signal.addEventListener("abort", () => reject(signal.reason), {
          once: true,
        });
      }),
  };
  const a = new AbortController(),
    b = new AbortController();
  const reads = [a, b].map((c) => fetchScreenerHeatmap(client, c.signal));
  a.abort();
  expect(upstream).toHaveLength(1);
  expect(upstream[0].aborted).toBe(false);
  b.abort();
  expect(upstream[0].aborted).toBe(true);
  expect((await Promise.allSettled(reads)).map((r) => r.status)).toEqual([
    "rejected",
    "rejected",
  ]);
});
