import { expect, test } from "vitest";
import { formatWsStateLabel } from "./data-plugins";

test("exchange health distinguishes socket state from REST", () => {
  const label = (state: string, on = true) =>
    formatWsStateLabel(state, on, (value) => value);
  expect(label("live")).toBe("Live WS");
  expect(label("live", false)).toBe("Off");
  expect(label("idle")).toBe("REST");
  for (const state of [
    "connecting",
    "reconnecting",
    "subscribed",
    "synchronizing",
    "stale",
    "gap",
    "disconnected",
  ]) {
    expect(["Live WS", "REST"]).not.toContain(label(state));
  }
});

test("failed refresh clears a previous live label and leaves the plugin settings alone", async () => {
  const { refreshSocketHealth } = await import("./data-plugins");
  const ac = new AbortController();
  const response = await refreshSocketHealth(
    {
      request: async () => {
        throw new Error("offline");
      },
    },
    ac.signal,
  );
  expect(response).toBeNull();
  const current = await refreshSocketHealth(
    {
      request: async <T>(path: string) => {
        expect(path).toBe("market/telemetry");
        return { venues: { lighter: { wsState: "gap" } } } as T;
      },
    },
    ac.signal,
  );
  expect(current?.lighter.wsState).toBe("gap");
});

test("data health shows the oldest event, active gaps, reconnects and the actual cooldown", async () => {
  const { healthMetrics } = await import("./data-plugins");
  const tel = {
    venue: "lighter",
    requestsToday: 2,
    weightToday: 28,
    wsReconnects: 3,
    errorsToday: 1,
    rateLimitsToday: 1,
    lastHttpStatus: 503,
    cooldownSec: 42,
    observedAtMs: 30_000,
    wsStreams: {
      "lighter:ETH": { state: "live", lastEventMs: 29_000, reconnects: 2 },
      "lighter:BTC": {
        state: "live",
        lastEventMs: 29_000,
        reconnects: 2,
        sequenceGaps: 7,
      },
      "lighter_testnet:BTC": {
        state: "synchronizing",
        lastEventMs: 18_000,
        missingFrom: 1,
        reconnects: 1,
      },
    },
  };
  expect(healthMetrics(tel)).toMatchObject({
    "Oldest event": "12s",
    Gaps: 1,
    Reconnects: 3,
    Cooldown: "42s",
    "Errors / Limits": "1 / 1",
    Weight: 28,
  });
  expect(
    healthMetrics({ ...tel, wsStreams: { a: { state: "connecting" } } })[
      "Oldest event"
    ],
  ).toBe("—");
  expect(
    healthMetrics({
      ...tel,
      wsStreams: { a: { state: "stale", lastEventMs: 31_000 } },
    })["Oldest event"],
  ).toBe("—");
  expect(healthMetrics(undefined).Weight).toBe("—");
  expect(formatWsStateLabel(undefined, true, (x) => x)).toBe("Unavailable");
});

test("Data Health distinguishes consumers, cache misses and the busiest minute budget", async () => {
  const { healthMetrics } = await import("./data-plugins");
  const snapshot = {
    venue: "lighter",
    requestsToday: 10,
    errorsToday: 0,
    rateLimitsToday: 0,
    wsSymbols: 1,
    wsConsumers: 12,
    chartHits: 1,
    chartReads: 4,
    minuteUsed: 44,
    minuteLimit: 57,
  };
  expect(healthMetrics(snapshot)).toMatchObject({
    "Streams / consumers": "1 / 12",
    "Chart cache": "25%",
    "Peak minute": "44 / 57",
  });
  expect(healthMetrics({ ...snapshot, chartReads: 0 })["Chart cache"]).toBe(
    "—",
  );
});
test("Trade warns only for the affected stream and removes a recovered warning", async () => {
  const { streamWarning } = await import("./data-plugins");
  const streams = {
    "hyperliquid_testnet:BTC": { state: "stale", lastEventMs: 1000 },
    "hyperliquid:BTC": { state: "live" },
  };
  const snap = {
    venue: "hyperliquid",
    errorsToday: 0,
    requestsToday: 1,
    rateLimitsToday: 0,
    wsStreams: streams,
    observedAtMs: 901000,
  };
  expect(streamWarning(snap, "hyperliquid_testnet", "BTC")).toBe("Stale · 15m");
  expect(streamWarning(snap, "hyperliquid", "BTC")).toBe("");
  expect(streamWarning(snap, "hyperliquid_testnet", "ETH")).toBe("");
  streams["hyperliquid_testnet:BTC"].state = "gap";
  expect(streamWarning(snap, "hyperliquid_testnet", "BTC")).toBe("Data gap");
  streams["hyperliquid_testnet:BTC"].state = "live";
  expect(streamWarning(snap, "hyperliquid_testnet", "BTC")).toBe("");
});

test("Check feed opens the affected exchange without selecting other providers", async () => {
  const { feedVenue } = await import("./data-plugins");
  const { pluginIdForMarketVenue } = await import("./market-data");
  for (const venue of ["lighter", "hyperliquid"]) {
    const id = pluginIdForMarketVenue(venue + "_testnet");
    expect(feedVenue("#data/exchanges?venue=" + id)).toBe(venue);
  }
  expect(feedVenue("#data/macro?venue=lighter")).toBe("");
  expect(feedVenue("#data/exchanges")).toBe("");
  expect(feedVenue("#data/exchanges?venue=unknown")).toBe("");
});
