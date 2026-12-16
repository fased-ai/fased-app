import { describe, expect, it } from "vitest";
import {
  formatRoundPhaseLabel,
  resolveRoundPhaseCountdown,
} from "./MineMarketChart";
import {
  computeRemainingSec,
  nextRoundStageDelayMs,
  resolveEffectiveEndsAtSec,
  resolveRoundPhaseStage,
} from "./RoundCountdown";
import { aggregatePastRounds } from "./MineRecordsPanel";

describe("resolveRoundPhaseCountdown", () => {
  it("counts down to commit close (endsAt - 60s) during Entry window", () => {
    expect(resolveRoundPhaseCountdown("commit", 600)).toEqual({
      phase: "COMMIT",
      label: "Entry",
      phaseSec: 540,
    });
    expect(resolveRoundPhaseCountdown("COMMIT", 77)).toEqual({
      phase: "COMMIT",
      label: "Entry",
      phaseSec: 17,
    });
  });

  it("flips dynamically to Reveal counting down to endsAt - 30s at <= 60s", () => {
    expect(resolveRoundPhaseCountdown("commit", 60)).toEqual({
      phase: "REVEAL",
      label: "Reveal",
      phaseSec: 30,
    });
    expect(resolveRoundPhaseCountdown("reveal", 48)).toEqual({
      phase: "REVEAL",
      label: "Reveal",
      phaseSec: 18,
    });
  });

  it("flips to Observe counting down to endsAt at <= 30s", () => {
    expect(resolveRoundPhaseCountdown("reveal", 30)).toEqual({
      phase: "OBSERVE",
      label: "Observe",
      phaseSec: 30,
    });
    expect(resolveRoundPhaseCountdown("locked", 12)).toEqual({
      phase: "OBSERVE",
      label: "Observe",
      phaseSec: 12,
    });
    expect(formatRoundPhaseLabel("LOCKED")).toBe("Observe");
    expect(formatRoundPhaseLabel("OBSERVE")).toBe("Observe");
  });

  it("preserves explicit settlement/settled phases", () => {
    expect(resolveRoundPhaseCountdown("SETTLING", 45)).toEqual({
      phase: "SETTLING",
      label: "Settling",
      phaseSec: 45,
    });
    expect(resolveRoundPhaseCountdown("SETTLED", 0)).toEqual({
      phase: "SETTLED",
      label: "Claim",
      phaseSec: 0,
    });
  });
});

describe("RoundCountdown discrete stage scheduler", () => {
  it("resolves discrete phase stages across 90s/60s/30s/0s boundaries", () => {
    expect(resolveRoundPhaseStage("COMMIT", 300)).toMatchObject({
      stage: "commit",
      phase: "COMMIT",
      pastCommitCutoff: false,
      withinCommitLead30s: false,
      withinClosing60s: false,
      isRolling: false,
    });
    expect(resolveRoundPhaseStage("COMMIT", 75)).toMatchObject({
      stage: "commit_lead",
      phase: "COMMIT",
      pastCommitCutoff: false,
      withinCommitLead30s: true,
      withinClosing60s: false,
      isRolling: false,
    });
    expect(resolveRoundPhaseStage("COMMIT", 45)).toMatchObject({
      stage: "reveal",
      phase: "REVEAL",
      pastCommitCutoff: true,
      withinCommitLead30s: false,
      withinClosing60s: true,
      isRolling: false,
    });
    expect(resolveRoundPhaseStage("COMMIT", 12)).toMatchObject({
      stage: "observe",
      phase: "OBSERVE",
      pastCommitCutoff: true,
      withinClosing60s: true,
      isRolling: false,
    });
    expect(resolveRoundPhaseStage("COMMIT", 0)).toMatchObject({
      stage: "rolling",
      pastCommitCutoff: true,
      withinClosing60s: false,
      isRolling: true,
    });
  });

  it("jumps directly to the next discrete threshold crossing instead of ticking at 1 Hz", () => {
    const endsAtSec = 1000;
    // At t = 700s -> rem = 300s -> next crossing is rem <= 90s at t > 909s (delay ~209s)
    const d1 = nextRoundStageDelayMs(endsAtSec, 700_000)!;
    expect(d1).toBeGreaterThan(208_000);
    expect(computeRemainingSec(endsAtSec, 700_000 + d1)).toBe(90);

    // At t = 910s -> rem = 90s -> next crossing is rem <= 60s at t > 939s (delay ~29s)
    const d2 = nextRoundStageDelayMs(endsAtSec, 910_000)!;
    expect(d2).toBeGreaterThan(28_000);
    expect(computeRemainingSec(endsAtSec, 910_000 + d2)).toBe(60);

    // At t = 940s -> rem = 60s -> next crossing is rem <= 30s at t > 969s (delay ~29s)
    const d3 = nextRoundStageDelayMs(endsAtSec, 940_000)!;
    expect(computeRemainingSec(endsAtSec, 940_000 + d3)).toBe(30);

    // At t = 970s -> rem = 30s -> next crossing is rem <= 0s at t > 999s (delay ~29s)
    const d4 = nextRoundStageDelayMs(endsAtSec, 970_000)!;
    expect(computeRemainingSec(endsAtSec, 970_000 + d4)).toBe(0);

    // At rem === 0 -> no more stage transitions
    expect(nextRoundStageDelayMs(endsAtSec, 1_000_000)).toBeNull();
    expect(resolveEffectiveEndsAtSec(0, 120, 10_000)).toBeCloseTo(130, 5);
  });
});

describe("aggregatePastRounds", () => {
  it("sums all multi-range commit legs only once a return is confirmed", () => {
    const history = [0, 1, 2, 3, 4].map((sel, i) => ({
      id: `ment-${i}`,
      walletId: "w-1",
      cluster: "devnet",
      roundSlot: 460,
      kind: "commit",
      selection: sel,
      strategyId: "wide",
      amountSol: 0.01,
      amountSat: 0,
      amountBtc: 0,
      txSignature: "sig-460",
      status: "confirmed",
      createdAt: 1796070447,
    }));
    expect(aggregatePastRounds([], history, 461)).toEqual([]);
    const rows = aggregatePastRounds(
      [],
      [
        ...history,
        { ...history[0], id: "sol-460", kind: "claim_sol", amountSol: 0.046 },
      ],
      461,
    );
    expect(rows[0].solReturnLamports).toBe(46_000_000n);
    expect(rows).toHaveLength(1);
    expect(rows[0].roundSlot).toBe(460);
    expect(rows[0].entryCount).toBe(5);
    expect(rows[0].committedLamports).toBe(50_000_000n);
    expect(rows[0].curveWeights).toEqual([2000, 2000, 2000, 2000, 2000]);
  });
});

it("keeps the live #2448 pool separate from the #2449 entry window", async () => {
  const { liveMiningPool } = await import("./mine-format");
  const feed = {
    liveRaceSlot: 2448,
    roundSlot: 2449,
    totalPoolSol: 0,
    minerCount: 0,
    livePool: { roundSlot: 2448, poolSol: 0.12, entries: 10 },
  };
  expect(liveMiningPool(feed)).toEqual(feed.livePool);
  expect(liveMiningPool({ ...feed, liveRaceSlot: 2449 })).toBeNull();
  expect(liveMiningPool({ ...feed, livePool: undefined })).toBeNull();
  const empty = { roundSlot: 2448, poolSol: 0, entries: 0 };
  expect(liveMiningPool({ ...feed, livePool: empty })).toEqual(empty);
});
