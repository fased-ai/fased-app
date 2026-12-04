import { describe, expect, it } from "vitest";
import {
  formatRoundPhaseLabel,
  resolveRoundPhaseCountdown,
} from "./MineMarketChart";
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

describe("aggregatePastRounds", () => {
  it("sums all multi-range commit legs for unsettled history-only rounds", () => {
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
    const rows = aggregatePastRounds([], history, 461);
    expect(rows).toHaveLength(1);
    expect(rows[0].roundSlot).toBe(460);
    expect(rows[0].entryCount).toBe(5);
    expect(rows[0].committedLamports).toBe(50_000_000n);
    expect(rows[0].curveWeights).toEqual([2000, 2000, 2000, 2000, 2000]);
  });
});
