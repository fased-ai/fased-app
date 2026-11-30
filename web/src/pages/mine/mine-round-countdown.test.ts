import { describe, expect, it } from "vitest";
import {
  formatRoundPhaseLabel,
  resolveRoundPhaseCountdown,
} from "./MineMarketChart";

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

  it("flips to Locked counting down to endsAt at <= 30s", () => {
    expect(resolveRoundPhaseCountdown("reveal", 30)).toEqual({
      phase: "LOCKED",
      label: "Locked",
      phaseSec: 30,
    });
    expect(resolveRoundPhaseCountdown("locked", 12)).toEqual({
      phase: "LOCKED",
      label: "Locked",
      phaseSec: 12,
    });
    expect(formatRoundPhaseLabel("LOCKED")).toBe("Locked");
  });

  it("preserves explicit settlement/settled phases", () => {
    expect(resolveRoundPhaseCountdown("SETTLING", 45)).toEqual({
      phase: "SETTLING",
      label: "Settlement",
      phaseSec: 45,
    });
    expect(resolveRoundPhaseCountdown("SETTLED", 0)).toEqual({
      phase: "SETTLED",
      label: "Claim",
      phaseSec: 0,
    });
  });
});
