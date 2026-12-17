import { walletRoundHistory } from "./mine-round-history";
import { describe, expect, it, vi } from "vitest";
import {
  mergePortfolioArchive,
  summarizePortfolioRounds,
} from "./MinePortfolioPage";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  ActivityAmount,
  aggregatePastRounds,
  MineActiveSessionsStrip,
  MineRoundReceipt,
} from "./MineRecordsPanel";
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
    // Preserve the commitments for reconciliation without reporting an unproven loss.
    expect(records).toEqual([]);
    expect(mergePortfolioArchive(portfolio, [], 905)).toEqual([]);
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
    expect(records[0].solReturnLamports).toBe(45_000_000n);
    expect(
      aggregatePastRounds([{ ...claimedItem, btcClaimed: true }], [], 905)[0]
        .solReturnLamports,
    ).toBe(49_750_000n);
    expect(records[0].solUnclaimedLamports).toBe(45_000_000n);
    expect(records[0].btcEscapeLamports).toBe(4_750_000n);
    expect(records[0].hasUnclaimed).toBe(true);
  });
});

it("keeps #2339 principal, fallback and claim evidence separate after cleanup", () => {
  const archive = {
    roundSlot: 2339,
    start: 1797198000,
    moveBps: -12,
    rangeInnerBps: 5,
    rangeOuterBps: 20,
    entries: 5,
    exactHits: 1,
    winningRange: 1,
    stakeSol: 0.06,
    returnedSol: 0.055592508,
    stakeLamports: "60000000",
    returnedLamports: "55592508",
    fallbackPaidLamports: "3130194",
    completePrincipal: true,
    satAwarded: 0.342195534,
    btcAwarded: 0,
    rangeStakeLamports: Array(5).fill("12000000"),
  };
  const rows = mergePortfolioArchive([], [archive, archive], 2340);
  expect(rows).toHaveLength(1);
  expect(rows[0]).toMatchObject({
    solReturnLamports: 58722702n,
    committedLamports: 60000000n,
    satAwardedAtoms: 342195534n,
    satClaimedAtoms: 0n,
    solClaimedLamports: 0n,
  });
  const partial = {
    ...rows[0],
    solReturnLamports: 0n,
    solUnclaimedLamports: 12000000n,
    hasUnclaimed: true,
    satClaimedAtoms: 4n,
    entries: [
      {
        key: "batch",
        selection: 1,
        committedLamports: 12000000n,
        returnedLamports: 0n,
        satAwardedAtoms: 342195534n,
        exact: true,
        near: false,
      },
    ],
  };
  expect(mergePortfolioArchive([partial], [archive], 2340)[0]).toMatchObject({
    solReturnLamports: 58722702n,
    entries: [],
    hasUnclaimed: true,
    solUnclaimedLamports: 12000000n,
    satClaimedAtoms: 4n,
  });
  expect(
    mergePortfolioArchive([], [{ ...archive, completePrincipal: false }], 2340),
  ).toHaveLength(0);
  expect(mergePortfolioArchive([], [archive], 2339)).toHaveLength(0);
});

it("uses only live claim evidence for badges even when two closed receipts have stale flags", () => {
  const old = [460, 475].map((roundSlot) =>
    makeClaimItem({
      roundSlot,
      solLamports: "12000000",
      solClaimed: false,
      btcClaimed: false,
      btcAtoms: "11",
      vestedSatAtoms: "24",
    }),
  );
  const history = summarizePortfolioRounds(old, [], [], new Map(), 905);
  expect(history.map((r) => r.hasUnclaimed)).toEqual([false, false]);
  const current = {
    ...old[0],
    solClaimed: true,
    btcClaimed: true,
    vestedSatAtoms: "3",
  };
  const row = summarizePortfolioRounds(old, [current], [], new Map(), 905).find(
    (r) => r.roundSlot === 460,
  )!;
  expect([
    row.solUnclaimedLamports,
    row.satUnclaimedAtoms,
    row.btcUnclaimedAtoms,
  ]).toEqual([0n, 3n, 0n]);
});

it("preserves #2377 leg and reward precision in Activity", () => {
  const render = (entry: Partial<EntryHistoryItem>) =>
    renderToStaticMarkup(createElement(ActivityAmount, { entry }));
  expect(render({ amountSol: 0.012 })).toContain("0.012 SOL");
  expect(render({ amountSol: 0.000000001 })).toContain("0.000000001 SOL");
  expect(render({ amountSat: 0.342195534 })).toContain("0.342195534 WENSAT");
  expect(render({ amountBtc: 0.00000123 })).toContain("0.00000123 BTC");
  expect(render({ amountSol: 0.000605376, amountBtc: 0.00000001 })).toContain(
    "0.000605376 SOL · 0.00000001 BTC",
  );
  expect(render({})).toBe("");
});

it("counts settled and actionable legs on the same page once per wallet", async () => {
  const { recordedTotals } = await import("./MineWalletOverview");
  const settled = makeClaimItem({
    roundSlot: 2438,
    selection: 0,
    entryRow: 0,
    solClaimed: true,
    solLamports: "11000000",
    stakedSol: 0.012,
    satAwardedAtoms: "100000000",
  });
  const other = makeClaimItem({
    roundSlot: 2438,
    selection: 1,
    entryRow: 1,
    solLamports: "11999999",
    stakedSol: 0.012,
    btcAwardedAtoms: "1",
  });
  const snapshot = {
    settledItems: [settled, { ...other, btcAwardedAtoms: "0" }],
    claimItems: [other, other, { ...other, entryRow: 2, selection: 2 }],
  } as Parameters<typeof recordedTotals>[0];
  expect(recordedTotals(snapshot, 2439)).toEqual({
    count: 1,
    stake: 36000000n,
    returned: 34999998n,
    sat: 100000000n,
    btc: 2n,
  });
  expect(recordedTotals(snapshot, 2438).count).toBe(0);
  const [past] = aggregatePastRounds([], [], 2439, [], [other]);
  expect(past.hasUnclaimed).toBe(false);
  expect(past.btcAcquiredAtoms).toBe(1n);
  expect(past.solUnclaimedLamports).toBe(0n);
  const { journalMetadata, journalRoundInputs } =
    await import("./mine-journal-analytics");
  const metadata = journalMetadata(
    [],
    [
      {
        roundSlot: 2438,
        start: 1797257400,
        winningRange: 1,
        moveBps: -17,
        rangeInnerBps: 5,
        rangeOuterBps: 20,
        stakeSol: 0.012,
        returnedSol: 0.011999999,
        satAwarded: 0,
        btcAwarded: 0.00000001,
        entries: 1,
        exactHits: 1,
      },
    ],
  );
  expect(journalRoundInputs([past], metadata)[0]).toMatchObject({
    startSec: 1797257400,
    winningRange: 1,
    returnedSol: 0.011999999,
    btcAwarded: 0.00000001,
  });
});

it("distinguishes a wallet funding hold from a session budget top-up", () => {
  const session = {
    id: "low-sol-23",
    strategyId: "wide",
    status: "active",
    selectedSlots: [23, 26],
    depositSol: 0.12,
    perRoundSol: 0.06,
    roundsPlayed: 0,
    roundsCount: 2,
    fundingHold: { roundSlot: 23, shortLamports: "1", retryAt: 123 },
  } as Parameters<typeof MineActiveSessionsStrip>[0]["sessions"][number];
  const render = (s: typeof session) =>
    renderToStaticMarkup(
      createElement(MineActiveSessionsStrip, {
        sessions: [s],
        currentSlot: 23,
        busy: false,
        onDepositSession: () => {},
        onStopSession: () => {},
        onOpenActive: () => {},
      }),
    );
  const held = render(session);
  expect(held).toContain("Wallet short 0.000000001 SOL");
  expect(held).toContain("Stop");
  expect(held).not.toContain("+Deposit");
  expect(held).not.toContain("In round: 0.06 SOL");
  const missed = render({
    ...session,
    fundingHold: undefined,
    lastLowSolRound: 23,
  });
  expect(missed).toContain("Skipped #23");
  expect(missed).toContain('data-label="Next">#26');
  expect(missed).toContain("+Deposit");
});

it("opens both #2500 receipts after the live claim pages disappear", () => {
  for (const [paid, total, cost] of [
    ["2623666", "0.058883266", "0.001116734"],
    ["2623665", "0.058883265", "0.001116735"],
  ]) {
    const archive = {
      completePrincipal: true,
      roundSlot: 2500,
      start: 1797294600,
      entries: 5,
      stakeLamports: "60000000",
      returnedLamports: "56259600",
      fallbackPaidLamports: paid,
      rangeStakeLamports: [
        "10002000",
        "10002000",
        "10002000",
        "19284000",
        "10710000",
      ],
      winningRange: 3,
      moveBps: 6,
      rangeInnerBps: 5,
      rangeOuterBps: 20,
      exactHits: 1,
      stakeSol: 0.06,
      returnedSol: 0.0562596,
      satAwarded: 0.342195534,
      btcAwarded: 0,
    };
    const [round] = aggregatePastRounds([], [], 2501, [archive]);
    const html = renderToStaticMarkup(
      createElement(MineRoundReceipt, { round }),
    );
    for (const text of [
      "#2500",
      "Settled",
      "Winner · D",
      "0.019284",
      "0.0562596",
      "0.00" + paid,
      total,
      cost,
      "0.342195534 WENSAT",
      "0 BTC",
    ])
      expect(html).toContain(text);
    expect(html).not.toMatch(/Revealed|<button/);
    expect(
      aggregatePastRounds([], [], 2501, [
        { ...archive, completePrincipal: false },
      ]),
    ).toHaveLength(0);
  }
});

describe("Single wallet settlement across Mine, Journal and Portfolio", () => {
  const principal = {
    roundSlot: 2504,
    start: 1797297000,
    winningRange: 2,
    winningLetter: "C",
    moveBps: -5,
    rangeInnerBps: 5,
    rangeOuterBps: 20,
    entries: 5,
    exactHits: 1,
    completePrincipal: true,
    stakeSol: 0.06,
    returnedSol: 0.055451789,
    stakeLamports: "60000000",
    returnedLamports: "55451789",
    rangeStakeLamports: [
      "10002000",
      "10002000",
      "10002000",
      "19284000",
      "10710000",
    ],
    satAwarded: 0.342195534,
    btcAwarded: 0,
  };
  for (const paid of ["3238704", "3238705"]) {
    it(
      "preserves the confirmed #2504 fallback " +
        paid +
        " across stale replays",
      async () => {
        const { journalRoundInputs, journalMetadata } =
          await import("./mine-journal-analytics");
        const { recordedTotals } = await import("./MineWalletOverview");
        const receipt = { ...principal, fallbackPaidLamports: paid };
        const total = 55451789n + BigInt(paid);
        for (const rows of [
          [principal, receipt],
          [receipt, principal],
          [receipt, receipt],
        ]) {
          const records = aggregatePastRounds([], [], 2505, rows);
          const portfolio = mergePortfolioArchive([], rows, 2505);
          expect(portfolio).toHaveLength(1);
          expect(records).toHaveLength(1);
          expect(portfolio[0].solReturnLamports).toBe(total);
          expect(records[0].archive?.fallbackPaidLamports).toBe(paid);
          expect(
            journalRoundInputs(records, journalMetadata([], rows))[0]
              .returnedSol,
          ).toBe(Number(total) / 1e9);
          expect(
            recordedTotals(
              { archivedRounds: rows } as Parameters<typeof recordedTotals>[0],
              2505,
            ).returned,
          ).toBe(total);
          expect(records[0].hasUnclaimed).toBe(false);
        }
      },
    );
  }
  it("keeps vested-only rewards consistent when a page lacks the full award", () => {
    const item = makeClaimItem({ roundSlot: 2504, vestedSatAtoms: "17" });
    expect(
      summarizePortfolioRounds([], [item], [], new Map(), 2505)[0]
        .satAwardedAtoms,
    ).toBe(17n);
    expect(aggregatePastRounds([item], [], 2505)[0].satAwardedAtoms).toBe(17n);
  });
  it("excludes ambiguous payments in either order", () => {
    const rows = ["3238704", "3238705"].map((fallbackPaidLamports) => ({
      ...principal,
      fallbackPaidLamports,
    }));
    expect(mergePortfolioArchive([], rows, 2505)).toEqual([]);
    expect(mergePortfolioArchive([], rows.reverse(), 2505)).toEqual([]);
  });
  it("keeps all five legs of one batch and ignores duplicate, foreign and wrong-network records", () => {
    const commits = [0, 1, 2, 3, 4].map((selection) =>
      makeHistory({
        roundSlot: 2504,
        id: "leg" + selection,
        kind: "commit",
        amountSol: 0.012,
        txSignature: "batch",
        selection,
      }),
    );
    const history = [
      makeHistory({
        roundSlot: 2504,
        id: "paid",
        kind: "claim_sol",
        amountSol: 0.055451789,
      }),
      ...commits,
      commits[0],
      { ...commits[1], id: "foreign", walletId: "w2", amountSol: 1 },
      { ...commits[2], id: "other", cluster: "mainnet", amountSol: 1 },
    ];
    for (const rows of [history, [...history].reverse()]) {
      const rounds = walletRoundHistory(
        { walletId: "w1", cluster: "devnet", history: rows } as Parameters<
          typeof walletRoundHistory
        >[0],
        2505,
      );
      expect(rounds).toHaveLength(1);
      expect(rounds[0]).toMatchObject({
        entryCount: 5,
        committedLamports: 60000000n,
        solReturnLamports: 55451789n,
        curveWeights: [2000, 2000, 2000, 2000, 2000],
      });
    }
  });

  it("measures first visible payout per wallet separately and keeps history and hidden rows out", async () => {
    const { receiptVisibility } = await import("./mine-workspace-helpers");
    const mark = vi.fn();
    const origin = Date.now() - 2000;
    let show!: (entries: Partial<IntersectionObserverEntry>[]) => void;
    const page = { hidden: true };
    const node = { isConnected: true } as HTMLElement;
    const receipt = {
      ...principal,
      fallbackPaidLamports: "3238704",
      receiptTiming: { observedAtMs: origin + 1200, writeAtMs: origin + 1240 },
    };
    try {
      vi.stubGlobal("performance", { timeOrigin: origin, mark });
      vi.stubGlobal("document", page);
      vi.stubGlobal(
        "IntersectionObserver",
        class {
          constructor(callback: typeof show) {
            show = callback;
          }
          observe() {}
          disconnect() {}
          takeRecords() {
            return [];
          }
        },
      );
      const ref = receiptVisibility(receipt, "rounds", "first-wallet");
      const cleanup = ref?.(node);
      show([{ isIntersecting: true, time: 1400 }]);
      page.hidden = false;
      show([{ isIntersecting: false, time: 1470 }]);
      expect(mark).not.toHaveBeenCalled();
      show([{ isIntersecting: true, time: 1540 }]);
      cleanup?.();
      expect(mark).toHaveBeenCalledWith(
        "fased.mine.receipt.visible",
        expect.objectContaining({
          detail: expect.objectContaining({
            observationToWriteMs: 40,
            writeToVisibleMs: 300,
            round: 2504,
            surface: "rounds",
          }),
        }),
      );
      expect(
        receiptVisibility(receipt, "rounds", "first-wallet"),
      ).toBeUndefined();
      receiptVisibility(receipt, "rounds", "second-wallet")?.(node);
      show([{ isIntersecting: true, time: 1600 }]);
      expect(mark).toHaveBeenCalledTimes(2);
      expect(JSON.stringify(mark.mock.calls)).not.toMatch(
        /first-wallet|second-wallet|3238704/,
      );
      expect(receiptVisibility(principal, "detail")).toBeUndefined();
      expect(
        receiptVisibility(
          {
            ...receipt,
            receiptTiming: { observedAtMs: origin - 1, writeAtMs: origin + 12 },
          },
          "portfolio",
        ),
      ).toBeUndefined();
      expect(
        receiptVisibility(
          {
            ...receipt,
            receiptTiming: { observedAtMs: origin + 2, writeAtMs: origin + 1 },
          },
          "portfolio",
        ),
      ).toBeUndefined();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
