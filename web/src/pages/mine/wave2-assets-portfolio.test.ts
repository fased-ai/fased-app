import { describe, expect, it } from "vitest";
import { computeObservedMinerCurveBps } from "./MineAssetsPage";
import { summarizePortfolioRounds } from "./MinePortfolioPage";
import type {
  ClaimableRoundItem,
  EntryHistoryItem,
  LeaderboardRound,
} from "../../wen-mining";

describe("Wave 2 Assets & Portfolio parity", () => {
  it("prefers per-miner rangeStakeSol over single favoriteRange in computeObservedMinerCurveBps", () => {
    const rounds: LeaderboardRound[] = [
      {
        roundSlot: 1200,
        start: 1796000000,
        phase: "normal",
        settledAt: 1796000600,
        winningRange: 2,
        code: "C",
        moveBps: 2,
        innerBps: 5,
        outerBps: 20,
        poolSol: 1,
        minerCount: 1,
        minerSat: 100,
        crowdShares: [0.1, 0.2, 0.4, 0.2, 0.1],
        miners: [
          {
            address: "Miner111",
            shortAddress: "Mine…111",
            entries: 3,
            exactHits: 1,
            committedSol: 1,
            returnedSol: 0.995,
            netSol: -0.005,
            forfeitedSol: 0,
            roiBps: -50,
            earnedSat: 10,
            earnedBtc: 0,
            favoriteRange: 2,
            rangeStakeSol: [0.1, 0.2, 0.4, 0.2, 0.1],
          },
        ],
      },
    ];
    const bps = computeObservedMinerCurveBps("Miner111", rounds, 2);
    expect(bps).toEqual([1000, 2000, 4000, 2000, 1000]);
  });

  it("ignores failed history txs and tracks escapeSolLamports cleanly in summarizePortfolioRounds", () => {
    const items: ClaimableRoundItem[] = [
      {
        roundSlot: 1201,
        shardId: 0,
        page: 0,
        entryRow: 0,
        entriesMask: 1,
        selection: 2,
        selectionCode: "C",
        solLamports: "90000000",
        satAtoms: "0",
        vestedSatAtoms: "0",
        btcAtoms: "0",
        escapeSolLamports: "12000000",
        solClaimed: false,
        btcClaimed: false,
        stakedSol: 0.1,
        partialDualEscape: true,
        solEscape: true,
      },
    ];
    const history: EntryHistoryItem[] = [
      {
        id: "h-fail",
        walletId: "w1",
        cluster: "devnet",
        roundSlot: 1202,
        kind: "commit",
        amountSol: 0.5,
        status: "failed",
        createdAt: 1796000100,
      },
    ];
    const rounds = summarizePortfolioRounds(
      items,
      items,
      history,
      new Map(),
      1210,
    );
    expect(rounds.map((r) => r.roundSlot)).toEqual([1201]);
    // Unclaimed escape is actionable separately. Count it as returned only once paid.
    expect(rounds[0].solReturnLamports).toBe(90_000_000n);
    expect(
      summarizePortfolioRounds(
        items.map((item) => ({ ...item, btcClaimed: true })),
        [],
        history,
        new Map(),
        1210,
      )[0].solReturnLamports,
    ).toBe(102_000_000n);
    expect(rounds[0].solUnclaimedLamports).toBe(90_000_000n);
    expect(rounds[0].btcEscapeLamports).toBe(12_000_000n);
    expect(rounds[0].hasUnclaimed).toBe(true);
  });
});
