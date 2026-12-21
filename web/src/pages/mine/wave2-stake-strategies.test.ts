import { describe, expect, it } from "vitest";
import { computeFcodApyPct } from "./MineFcodStakingPanel";
import { computeStakeProjection, projectWensatStreamAt } from "./MineStakePage";
import {
  buildWenStrategyExportJson,
  normalizeStrategyImportObject,
  simulateStrategyOnRounds,
} from "./MineStrategiesPage";
import {
  DEFAULT_PIPELINES,
  backtestPipeline,
  sanitizePipeline,
} from "./mine-strategy-pipeline";
import type { LeaderboardRound } from "../../wen-mining";

function makeRound(
  slot: number,
  startSec: number,
  winningRange: number,
  moveBps: number,
  phase = "settled",
): LeaderboardRound {
  return {
    roundSlot: slot,
    start: startSec,
    settledAt: startSec + 600,
    phase,
    winningRange,
    code: ["A", "B", "C", "D", "E"][winningRange] ?? "C",
    moveBps,
    poolSol: 4,
    minerCount: 10,
    entryCount: 12,
    minerSat: 100,
    exactWinStakeSol: 1,
    totalCreditWeight: "1000000000000000",
    innerBps: 5,
    outerBps: 20,
    openPriceUsd: 100_000,
    closePriceUsd: 100_000 * (1 + moveBps / 10_000),
    rangeStakeSol: [0.8, 0.8, 0.8, 0.8, 0.8],
    crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
  };
}

describe("Wave 2 Stake + Strategies parity fixes", () => {
  it("guards WENSAT stake/unstake projections and handles auto-promote cleanly", () => {
    const blocked = computeStakeProjection({
      mode: "stake",
      parsedAtoms: 1_000_000_000n,
      activeBig: 0n,
      pendingBig: 0n,
      poolActiveBig: 10_000_000_000n,
      canActivate: false,
      minStakeAtoms: 1_000_000_000n,
      walletSatBig: 5_000_000_000n,
      hasStakingState: false,
      paused: false,
      phase: 1,
    });
    expect(blocked.validStakeAmount).toBe(false);
    expect(blocked.validUnstakeAmount).toBe(false);

    const promo = computeStakeProjection({
      mode: "unstake",
      parsedAtoms: 2_000_000_000n,
      activeBig: 5_000_000_000n,
      pendingBig: 5_000_000_000n,
      poolActiveBig: 20_000_000_000n,
      canActivate: true,
      minStakeAtoms: 1_000_000_000n,
      walletSatBig: 0n,
      hasStakingState: true,
      paused: false,
      phase: 1,
    });
    expect(promo.validUnstakeAmount).toBe(true);
    expect(promo.projectedSharePct).toBe("34.78");
  });

  it("projects WENSAT stream rewards using exact atom strings when present", () => {
    const out = projectWensatStreamAt(
      {
        observedAt: 1_700_000_000,
        streamEndTs: 1_700_001_000,
        streamRemainingBtc: 0.001,
        streamRemainingBtcAtoms: "100000",
        claimableBtc: 0.0005,
        claimableBtcAtoms: "50000",
        totalActiveSat: 1000,
        totalActiveSatAtoms: "1000000000000",
        userActiveSat: 250,
        userActiveSatAtoms: "250000000000",
        phase: 1,
      },
      1_700_000_500,
    );
    expect(out.streamRemainingBtc).toBe("50000");
    expect(out.claimableBtcAtoms).toBe("62500");
  });

  it("guards live FCOD APY with isStreaming and clamps remSec >= 60 & cap <= 9999", () => {
    const staleIdle = computeFcodApyPct({
      configured: true,
      isStreaming: false,
      annualizedApyPct: 500,
      liveStreamRemainingFcod: 0,
      effectiveAssetsFcod: 100,
      streamEndTs: 1_700_000_000,
      nowSec: 1_700_001_000,
      totalBuybackFcod: 0,
      buybacks: [],
      streamDays: 7,
    });
    expect(staleIdle.apyPct).toBeNull();

    const capped = computeFcodApyPct({
      configured: true,
      isStreaming: true,
      annualizedApyPct: undefined,
      liveStreamRemainingFcod: 100,
      effectiveAssetsFcod: 10,
      streamEndTs: 1_700_000_010,
      nowSec: 1_700_000_000,
      totalBuybackFcod: 0,
      buybacks: [],
      streamDays: 7,
    });
    expect(capped.apyPct).toBe(9999);
  });

  it("excludes void rounds from simulation totals and honors cadence/cooldown/maxDay", () => {
    const rounds = [
      makeRound(1, 1_700_000_000, 2, 0, "settled"),
      makeRound(2, 1_700_000_600, 2, 0, "void"),
      makeRound(3, 1_700_001_200, 2, 0, "settled"),
      makeRound(4, 1_700_001_800, 2, 0, "settled"),
      makeRound(5, 1_700_002_400, 2, 0, "settled"),
    ];
    const noVoidSim = simulateStrategyOnRounds(
      [1000, 2000, 4000, 2000, 1000],
      0.1,
      rounds,
    );
    expect(noVoidSim.totalCommitted).toBeCloseTo(0.4, 6);

    const gatedSim = simulateStrategyOnRounds(
      [1000, 2000, 4000, 2000, 1000],
      0.1,
      rounds,
      { cadence: 2, cooldownRounds: 1, maxRoundsPerUtcDay: 2 },
    );
    expect(gatedSim.skippedRounds).toBeGreaterThanOrEqual(2);
    expect(gatedSim.totalCommitted).toBeLessThanOrEqual(0.2001);
  });

  it("normalizes wen-strategy/1 string valueBps & everyNthRound on import", () => {
    const norm = normalizeStrategyImportObject({
      conditions: [
        {
          metric: "returnBps",
          lookbackMinutes: 60,
          operator: "gte",
          valueBps: "15" as unknown as number,
        },
      ],
      schedule: {
        everyNthRound: 3,
        perRoundSol: 0.02,
      },
    });
    expect(norm.conditions?.[0]?.valueBps).toBe(15);
    expect(norm.schedule?.cadence).toBe(3);
    expect(norm.schedule?.perRoundSol).toBe(0.02);

    // Export -> Import round-trip in canonical wen-strategy/1 format
    const exportedRaw = buildWenStrategyExportJson(
      {
        name: "Exported Edge",
        buckets: [1000, 2000, 4000, 2000, 1000],
        utcWindows: [{ startMinute: 60, endMinute: 120 }],
        conditions: [
          {
            metric: "returnBps",
            lookbackMinutes: 60,
            operator: "gte",
            valueBps: 15,
          },
        ],
        rules: [],
        schedule: {
          rounds: 12,
          cadence: 2,
          cooldownRounds: 1,
          maxRoundsPerUtcDay: 6,
          hours: 4,
        },
      },
      0.03,
    );
    const parsedExport = JSON.parse(exportedRaw);
    expect(parsedExport.schema).toBe("wen-strategy/1");
    const reimported = normalizeStrategyImportObject(parsedExport);
    expect(reimported.schedule?.cadence).toBe(2);
    expect(reimported.schedule?.cooldownRounds).toBe(1);
    expect(reimported.schedule?.perRoundSol).toBe(0.03);
    expect(reimported.conditions?.[0]?.valueBps).toBe(15);
  });

  it("enforces zero lookahead (bar.time + 600 <= startSec) in pipeline backtest", () => {
    const spec = sanitizePipeline(DEFAULT_PIPELINES[0]);
    const rStart = 1_700_001_200;
    const rounds = [
      {
        roundSlot: 10,
        start: rStart,
        winningRange: 2,
        moveBps: 0,
        openPriceUsd: 100_000,
        closePriceUsd: 100_000,
        poolSol: 4,
      },
    ];
    // Bar starting at rStart - 600 ends at rStart (eligible); bar starting at rStart - 300 ends AFTER rStart (must NOT leak)
    const barsWithFutureOverlap = [
      { time: rStart - 1200, open: 100, high: 101, low: 99, close: 100 },
      { time: rStart - 600, open: 100, high: 101, low: 99, close: 100 },
      { time: rStart - 300, open: 100, high: 150, low: 50, close: 140 },
    ];
    const barsWithoutOverlap = barsWithFutureOverlap.slice(0, 2);
    const resA = backtestPipeline({
      pipeline: spec,
      rounds,
      tenMinBars: barsWithFutureOverlap,
    });
    const resB = backtestPipeline({
      pipeline: spec,
      rounds,
      tenMinBars: barsWithoutOverlap,
    });
    expect(resA).toEqual(resB);

    const noStartRes = backtestPipeline({
      pipeline: spec,
      rounds: [{ ...rounds[0], start: 0 }],
      tenMinBars: barsWithFutureOverlap,
    });
    expect(noStartRes.roundsTested).toBe(1);
  });
});

import { replayWindowRounds } from "./MineStrategiesPage";
it("never substitutes all history for an empty backtest window or includes future rounds", () => {
  const now = 2000000,
    old = makeRound(1, now - 8 * 86400, 1, 10),
    future = makeRound(2, now + 10, 1, 10),
    recent = makeRound(3, now - 600, 1, 10);
  expect(replayWindowRounds([old, future], "24h", now)).toEqual([]);
  expect(replayWindowRounds([old, recent, future], "7d", now)).toEqual([
    recent,
  ]);
  const many = Array.from({ length: 40 }, (_, i) =>
    makeRound(i + 1, now - 600 * (40 - i), 2, 0),
  );
  const sim = simulateStrategyOnRounds(
    [2000, 2000, 2000, 2000, 2000],
    0.06,
    many,
    { cadence: 2 },
  );
  expect(sim.outcomes.map((o) => o.slot)).toEqual(
    many
      .filter((_, i) => i % 2 === 0)
      .reverse()
      .map((r) => String(r.roundSlot)),
  );
  expect(
    simulateStrategyOnRounds([2000, 2000, 2000, 2000, 2000], 0.06, many)
      .outcomes,
  ).toHaveLength(40);
});
