import { describe, expect, it } from "vitest";
import { summarizePortfolioRounds } from "./MinePortfolioPage";
import { aggregatePastRounds } from "./MineRecordsPanel";
import type {
  ClaimableRoundItem,
  EntryHistoryItem,
  LeaderboardRound,
} from "../../wen-mining";

function makeHistory(
  overrides: Partial<EntryHistoryItem> &
    Pick<EntryHistoryItem, "id" | "roundSlot" | "kind">,
): EntryHistoryItem {
  return {
    walletId: "w1",
    cluster: "devnet",
    status: "confirmed",
    createdAt: 1_796_000_000,
    ...overrides,
  };
}

function makeClaimItem(
  overrides: Partial<ClaimableRoundItem> &
    Pick<ClaimableRoundItem, "roundSlot">,
): ClaimableRoundItem {
  return {
    shardId: 0,
    page: 0,
    entryRow: 0,
    entriesMask: 1,
    selection: 2,
    selectionCode: "C",
    solLamports: "0",
    satAtoms: "0",
    vestedSatAtoms: "0",
    btcAtoms: "0",
    solClaimed: false,
    btcClaimed: false,
    stakedSol: 0.01,
    ...overrides,
  };
}

describe("History claim join parity (summarizePortfolioRounds & aggregatePastRounds)", () => {
  const protoBySlot = new Map<number, LeaderboardRound>([
    [
      900,
      {
        roundSlot: 900,
        start: 1_796_000_000,
        settledAt: 1_796_000_600,
        phase: "normal",
        code: "C",
        winningRange: 2,
        moveBps: 1,
        poolSol: 1,
        minerCount: 2,
        minerSat: 10,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      },
    ],
  ]);

  it("joins claim_sol/claim_sat/claim_btc onto history-only commits in chronological order", () => {
    const history: EntryHistoryItem[] = [
      makeHistory({
        id: "h1",
        roundSlot: 900,
        kind: "commit",
        selection: 2,
        amountSol: 0.01,
      }),
      makeHistory({
        id: "h2",
        roundSlot: 900,
        kind: "claim_sol",
        amountSol: 0.012,
      }),
      makeHistory({
        id: "h3",
        roundSlot: 900,
        kind: "claim_sat",
        amountSat: 4.5,
      }),
      makeHistory({
        id: "h4",
        roundSlot: 900,
        kind: "claim_btc",
        amountBtc: 0.00015,
      }),
    ];

    const portfolio = summarizePortfolioRounds(
      [],
      [],
      history,
      protoBySlot,
      905,
    );
    expect(portfolio).toHaveLength(1);
    expect(portfolio[0].entryCount).toBe(1);
    expect(portfolio[0].committedLamports).toBe(10_000_000n);
    expect(portfolio[0].solReturnLamports).toBe(12_000_000n);
    expect(portfolio[0].solClaimedLamports).toBe(12_000_000n);
    expect(portfolio[0].satAwardedAtoms).toBe(4_500_000_000n);
    expect(portfolio[0].satVestedAtoms).toBe(4_500_000_000n);
    expect(portfolio[0].btcAcquiredAtoms).toBe(15_000n);

    const records = aggregatePastRounds([], history, 905);
    expect(records).toHaveLength(1);
    expect(records[0].entryCount).toBe(1);
    expect(records[0].committedLamports).toBe(10_000_000n);
    expect(records[0].solReturnLamports).toBe(12_000_000n);
    expect(records[0].satAwardedAtoms).toBe(4_500_000_000n);
    expect(records[0].btcAcquiredAtoms).toBe(15_000n);
  });

  it("joins history claims before commits (reverse chronological) without double-counting entryCount", () => {
    const history: EntryHistoryItem[] = [
      makeHistory({
        id: "h4",
        roundSlot: 901,
        kind: "claim_btc",
        amountBtc: 0.0002,
      }),
      makeHistory({
        id: "h3",
        roundSlot: 901,
        kind: "claim_sat",
        amountSat: 3.0,
      }),
      makeHistory({
        id: "h2",
        roundSlot: 901,
        kind: "claim_sol",
        amountSol: 0.0095,
      }),
      makeHistory({
        id: "h1",
        roundSlot: 901,
        kind: "commit",
        selection: 1,
        amountSol: 0.01,
      }),
    ];

    const portfolio = summarizePortfolioRounds(
      [],
      [],
      history,
      protoBySlot,
      905,
    );
    expect(portfolio).toHaveLength(1);
    expect(portfolio[0].entryCount).toBe(1);
    expect(portfolio[0].committedLamports).toBe(10_000_000n);
    expect(portfolio[0].solReturnLamports).toBe(9_500_000n);
    expect(portfolio[0].satAwardedAtoms).toBe(3_000_000_000n);
    expect(portfolio[0].btcAcquiredAtoms).toBe(20_000n);

    const records = aggregatePastRounds([], history, 905);
    expect(records).toHaveLength(1);
    expect(records[0].entryCount).toBe(1);
    expect(records[0].committedLamports).toBe(10_000_000n);
    expect(records[0].solReturnLamports).toBe(9_500_000n);
    expect(records[0].satAwardedAtoms).toBe(3_000_000_000n);
    expect(records[0].btcAcquiredAtoms).toBe(20_000n);
  });

  it("accumulates multi-leg history-only commits for the same round", () => {
    const history: EntryHistoryItem[] = [
      makeHistory({
        id: "m1",
        roundSlot: 902,
        kind: "commit",
        selection: 1,
        amountSol: 0.01,
      }),
      makeHistory({
        id: "m2",
        roundSlot: 902,
        kind: "commit",
        selection: 2,
        amountSol: 0.02,
      }),
    ];

    const portfolio = summarizePortfolioRounds(
      [],
      [],
      history,
      protoBySlot,
      905,
    );
    expect(portfolio).toHaveLength(1);
    expect(portfolio[0].entryCount).toBe(2);
    expect(portfolio[0].committedLamports).toBe(30_000_000n);

    const records = aggregatePastRounds([], history, 905);
    expect(records).toHaveLength(1);
    expect(records[0].entryCount).toBe(2);
    expect(records[0].committedLamports).toBe(30_000_000n);
  });

  it("never double-counts on-chain settledItems/claimItems when matching history claims exist", () => {
    const onChainItem = makeClaimItem({
      roundSlot: 903,
      selection: 2,
      stakedSol: 0.01,
      solLamports: "12000000",
      solClaimed: true,
      satAtoms: "0",
      vestedSatAtoms: "0",
      satAwardedAtoms: "4500000000",
      satClaimedAtoms: "4500000000",
      btcAtoms: "15000",
      btcAwardedAtoms: "15000",
      btcClaimed: true,
    });
    const history: EntryHistoryItem[] = [
      makeHistory({
        id: "c1",
        roundSlot: 903,
        kind: "claim_sol",
        amountSol: 0.012,
      }),
      makeHistory({
        id: "c2",
        roundSlot: 903,
        kind: "claim_sat",
        amountSat: 4.5,
      }),
      makeHistory({
        id: "c3",
        roundSlot: 903,
        kind: "claim_btc",
        amountBtc: 0.00015,
      }),
    ];

    const portfolio = summarizePortfolioRounds(
      [onChainItem],
      [],
      history,
      protoBySlot,
      905,
    );
    expect(portfolio).toHaveLength(1);
    expect(portfolio[0].solReturnLamports).toBe(12_000_000n);
    expect(portfolio[0].solClaimedLamports).toBe(12_000_000n);
    expect(portfolio[0].satAwardedAtoms).toBe(4_500_000_000n);
    expect(portfolio[0].btcAcquiredAtoms).toBe(15_000n);

    const records = aggregatePastRounds([onChainItem], history, 905);
    expect(records).toHaveLength(1);
    expect(records[0].solReturnLamports).toBe(12_000_000n);
    expect(records[0].satAwardedAtoms).toBe(4_500_000_000n);
    expect(records[0].btcAcquiredAtoms).toBe(15_000n);
  });

  it("tracks claimed satAwardedAtoms/btcAwardedAtoms and separate escapeSolLamports cleanly", () => {
    const claimedItem = makeClaimItem({
      roundSlot: 904,
      selection: 2,
      stakedSol: 0.05,
      solLamports: "45000000",
      solClaimed: false,
      satAtoms: "0",
      vestedSatAtoms: "0",
      satAwardedAtoms: "12000000000",
      satClaimedAtoms: "12000000000",
      btcAtoms: "0",
      btcAwardedAtoms: "25000",
      btcClaimed: false,
      solEscape: true,
      escapeSolLamports: "4750000",
    });

    const records = aggregatePastRounds([claimedItem], [], 905);
    expect(records).toHaveLength(1);
    expect(records[0].satAwardedAtoms).toBe(12_000_000_000n);
    expect(records[0].btcAcquiredAtoms).toBe(25_000n);
    expect(records[0].solReturnLamports).toBe(49_750_000n);
    expect(records[0].solUnclaimedLamports).toBe(45_000_000n);
    expect(records[0].btcEscapeLamports).toBe(4_750_000n);
    expect(records[0].hasUnclaimed).toBe(true);
  });
});
