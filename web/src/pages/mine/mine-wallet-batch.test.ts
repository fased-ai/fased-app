import {
  GroupBudget,
  reviewTaskGroup,
  projectedMembers,
  memberSummary,
  taskRoundProgress,
} from "./MineTaskGroup";
import {
  createMiningTaskGroup,
  type TaskPulse,
  type UniversalTask,
} from "../../tasks";
import { MineAllocationCurve } from "../MineAllocationCurve";
import { fetchFunding, fundingSOL, fundingStatus } from "./mine-funding";
import { createElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { it, expect, vi } from "vitest";
import type { SolanaWallet } from "../../wallets";
import type { ClaimableRoundItem } from "../../wen-mining";
import {
  MineWalletBatch,
  remainingBatch,
  executionStatus,
  sessionExecutionStatus,
  checkWalletBatch,
  sessionPolicyHash,
  sessionWalletBinding,
  planWallets,
  reviewedBatchWeights,
} from "./MineWalletBatch";
import { roundScenarios } from "./MineOutcome";
import { MineAllocationFit, draftAllocationPreset } from "./MineAllocationFit";
import { DEFAULT_PRESETS } from "../../wen-mining";
import {
  suggestAllocation,
  computeMiningBudget,
  fitAllocationWeightsToBudget,
  allocateLamportsToRanges,
  computeMinPerRoundLamports,
} from "./mine-budget";
import { claimSummary } from "./mine-round-history";
import { computeTradingJournal } from "./mine-journal-analytics";
const wide = Array(5).fill(2000);
const wallets = Array.from(
  { length: 6 },
  (_, i) =>
    ({
      id: String(i),
      role: "mining",
      custody: "native_signer",
      rpc: { configured: true, cluster: "devnet" },
      name: "Miner " + i,
      publicKey: "owner-" + i,
      policy: {
        approvalMode: "bounded_auto",
        policyHash: "v1",
        solCap: { maxPerTxRaw: "100000000" },
        mining: {
          cluster: "devnet",
          maxSolPerRoundLamports: "90000000",
          maxDailySolLamports: "200000000",
        },
      },
    }) as unknown as SolanaWallet,
);
it("binds only opted-in Devnet sessions to each wallet's own current policy", () => {
  const opted = {
    ...wallets[0],
    policy: {
      ...wallets[0].policy,
      mining: { ...wallets[0].policy.mining!, allowPasswordlessSessions: true },
    },
  };
  expect(
    [opted, wallets[1]].map((w) => sessionPolicyHash(w, "devnet")),
  ).toEqual(["v1", undefined]);
  expect(sessionPolicyHash(opted, "mainnet-beta")).toBeUndefined();
  expect(
    sessionPolicyHash(
      { ...opted, policy: { ...opted.policy, frozen: true } },
      "devnet",
    ),
  ).toBeUndefined();
  expect(
    sessionPolicyHash(
      { ...opted, policy: { ...opted.policy, approvalMode: "manual_review" } },
      "devnet",
    ),
  ).toBeUndefined();
  expect(
    sessionPolicyHash(
      { ...opted, policy: { ...opted.policy, policyHash: "v2" } },
      "devnet",
    ),
  ).toBe("v2");
});

it("preserves every lamport across six separately bounded wallets", () => {
  const rows = planWallets(wallets, "0.360000001", true, wide, 1, false);
  expect(rows.map((r) => r.error)).toEqual(Array(6).fill(undefined));
  expect(rows.map((r) => r.deposit)).toEqual([
    60000001n,
    ...Array(5).fill(60000000n),
  ]);
  expect(
    planWallets(wallets.slice(0, 2), "0.06", false, wide, 1, false).map(
      (r) => r.perRound,
    ),
  ).toEqual([60000000n, 60000000n]);
});
it("blocks duplicate owners, invalid splits, changed limits and frozen wallets", () => {
  const w = wallets[0];
  expect(
    planWallets(
      [{ ...w, dailyReservedLamports: "140000000" }],
      "0.06",
      false,
      wide,
      1,
      false,
    )[0].error,
  ).toMatch(/daily/);
  expect(
    planWallets(
      [
        {
          ...w,
          policy: {
            ...w.policy,
            solCap: { ...w.policy.solCap, maxPerTxRaw: "60009999" },
          },
        },
      ],
      "0.06",
      false,
      wide,
      1,
      false,
    )[0].error,
  ).toMatch(/fees/);
  expect(
    planWallets([w, { ...w, id: "alias" }], "0.06", false, wide, 1, false),
  ).toEqual([]);
  expect(
    planWallets(wallets, "0.06", true, wide, 1, false).every((m) => m.error),
  ).toBe(true);
  expect(planWallets([w], "0.095", false, wide, 1, false)[0].error).toMatch(
    /round/,
  );
  expect(
    planWallets(
      [{ ...w, policy: { ...w.policy, frozen: true } }],
      "0.06",
      false,
      wide,
      1,
      false,
    )[0].error,
  ).toBe("Unavailable");
});
it("shows the actual five net examples and keeps incomplete winners out of range analytics", () => {
  const budget = computeMiningBudget({
    depositInput: "0.06",
    roundsCount: 1,
    weightsBps: wide,
  });
  expect(roundScenarios(budget, 5, 20).map((s) => s.back)).toEqual([
    "0.05514",
    "0.05544",
    "0.05574",
    "0.05544",
    "0.05514",
  ]);
  const rounds = [null, 0, 4, 4].map((winningRange, roundSlot) => ({
    roundSlot,
    winningRange,
    committedSol: 0.06,
    returnedSol: 0.05514,
    satAwarded: 0,
  }));
  expect(
    computeTradingJournal({ rounds }).byRange.map((r) => [r.key, r.rounds]),
  ).toEqual([
    ["A", 1],
    ["E", 2],
  ]);
});
it("deduplicates claim rows, preserves separate entries and counts staking once", () => {
  const c = {
    roundSlot: 2362,
    shardId: 0,
    page: 0,
    entryRow: 0,
    solLamports: "57",
    btcAtoms: "120",
    solClaimed: true,
    btcClaimed: false,
    vestedSatAtoms: "2",
  } as ClaimableRoundItem;
  expect(
    claimSummary([c, c, { ...c, entryRow: 1, btcClaimed: true }], 0.00000001),
  ).toEqual({ sol: 0n, btc: 120n, sat: 4n, staking: 1n, count: 2 });
});

it("checks all six owners without signing and stops on the first unverified wallet", async () => {
  const members = planWallets(wallets, "0.06", false, wide, 1, false);
  const round = {
    roundSlot: 2362,
    programId: "p",
    ledgerId: "l",
    remainingSec: 90,
  } as Parameters<typeof checkWalletBatch>[3];
  let low = false;
  let mismatch = false;
  const seen: string[] = [];
  const core = {
    request: async (path: string, method?: string) => {
      if (method && method !== "GET") throw Error("Unexpected write");
      if (path === "wallets") return { wallets };
      if (path.startsWith("tasks?")) return { tasks: [] };
      const walletId = path.split("walletId=")[1];
      if (path.startsWith("mining/status?"))
        return {
          cluster: "devnet",
          round,
          sessions: [],
          lifecycle: {
            walletId,
            miningEnabled: true,
            rpcVerified: true,
            selfKeeperEnabled: true,
          },
        };
      if (path.startsWith("mining/funding?"))
        return {
          cluster: "devnet",
          walletId,
          roundSlot: 2362,
          balanceLamports: low && walletId === "1" ? "65000000" : "1000000000",
          rentLamports: "6509600",
          feeLamports: "50000",
          reserveLamports: "0",
        };
      if (path.startsWith("mining/portfolio?"))
        return {
          cluster: "devnet",
          walletId,
          walletPublicKey:
            mismatch && walletId === "2" ? "wrong" : "owner-" + walletId,
          solBalanceLamports: "1000000000",
        };
      throw Error("Unexpected path");
    },
  } as unknown as Parameters<typeof checkWalletBatch>[0];
  const check = () =>
    checkWalletBatch(
      core,
      members,
      [2362],
      round,
      "wide",
      () => {},
      (id) => seen.push(id),
    );
  await check();
  expect(seen).toEqual(wallets.map((w) => w.id));
  seen.length = 0;
  low = true;
  await expect(check()).rejects.toThrow(/Insufficient SOL/);
  low = false;
  seen.length = 0;
  mismatch = true;
  await expect(check()).rejects.toThrow(/verify wallet balance/);
  expect(seen).toEqual(["0", "1"]);
});

vi.mock("../../components/shared", () => ({
  Dialog: ({ children }: { children: ReactNode }) => children,
}));
it("shows the exact deposit, per-round amount and confirmation total", () => {
  for (const amount of ["0.069", "0.060000001"]) {
    const html = renderToStaticMarkup(
      createElement(MineWalletBatch, {
        core: { request: vi.fn() },
        wallets,
        initial: wallets[0].id,
        amount,
        weights: wide,
        slots: [2362],
        consecutive: false,
        onClose: () => {},
        onSchedule: () => {},
        busy: false,
        results: {},
      }),
    );
    expect(html).toContain(amount + " SOL / round");
    expect(html).toContain("1 wallet · " + amount + " SOL total deposit");
    expect(html).toContain("Schedule 1 wallet · " + amount + " SOL");
  }
});

it("prices each wallet independently across all scheduled rounds", async () => {
  const { combinedScenarios } = await import("./MineOutcome");
  const rows = planWallets(wallets.slice(0, 2), "0.12", false, wide, 2, true);
  const scenarios = combinedScenarios(rows, wide, 2, 5, 20);
  expect(scenarios.map((r) => r.range)).toEqual(["A", "B", "C", "D", "E"]);
  expect(scenarios[2]).toMatchObject({ back: "0.22296", deduction: "0.01704" });
  expect(
    combinedScenarios([{ ...rows[0], error: "Blocked" }], wide, 2, 5, 20),
  ).toEqual([]);
  expect(combinedScenarios([], wide, 2, 5, 20)).toEqual([]);
  const split = planWallets(
    wallets.slice(0, 2),
    "0.120000001",
    true,
    wide,
    1,
    false,
  );
  for (const s of combinedScenarios(split, wide, 1, 5, 20)) {
    expect(Math.round((Number(s.back) + Number(s.deduction)) * 1e9)).toBe(
      120000001,
    );
  }
});

it("keeps #2438 visible after the schedule closes until the live round ends", () => {
  const row = {
    walletId: "one",
    roundSlot: 2438,
    committed: 5,
    revealed: 0,
    pending: 0,
  };
  expect(executionStatus(row, 2438)).toBe("#2438 · 5 committed");
  expect(executionStatus({ ...row, revealed: 3 }, 2438)).toBe(
    "#2438 · 3/5 revealed",
  );
  expect(executionStatus({ ...row, revealed: 5 }, 2439)).toBe(
    "#2438 · 5/5 revealed",
  );
  expect(executionStatus({ ...row, committed: 0, pending: 5 }, 2438)).toBe(
    "#2438 · 5 pending",
  );
  expect(executionStatus(row, 2440)).toBe("");
  expect(executionStatus(row, 2437)).toBe("");
});

it("compares two #2438 positions with fallback once per wallet and separates awards from claims", async () => {
  const { recordedTotals, WalletComparison } =
    await import("./MineWalletOverview");
  const p = {
    archivedRounds: [
      {
        roundSlot: 2438,
        entries: 5,
        completePrincipal: true,
        stakeLamports: "60000000",
        returnedLamports: "55534229",
        fallbackPaidLamports: "3172155",
        rangeStakeLamports: Array(5).fill("12000000"),
        satAwarded: 0.342195534,
        btcAwarded: 0.00000001,
      },
    ],
  } as unknown as Parameters<typeof recordedTotals>[0];
  const history = recordedTotals(p, 2439);
  const members = wallets.slice(0, 2);
  const rows = members.map((wallet) => ({
    wallet,
    history,
    balance: 500000000n,
    claims: claimSummary([]),
  }));
  const render = (n: number) =>
    renderToStaticMarkup(
      createElement(WalletComparison, {
        members,
        wallets: members,
        rows: rows.slice(0, n),
        cluster: "devnet",
        tasks: [],
        checked: 2,
        onSelect: () => {},
      }),
    );
  const both = render(2);
  for (const amount of [
    "0.12",
    "0.117412768",
    "−0.002587232",
    "0.684391068",
    "0.00000002",
    "−0.001293616",
  ])
    expect(both).toContain(">" + amount + "<");
  expect(both).toContain("No pending mining claims");
  const partial = render(1);
  expect(partial).toContain("Unavailable");
  expect(partial).toContain("Subtotal");
  expect(partial).not.toContain("No pending mining claims");
  expect(partial).not.toContain("0.117412768");
  expect(render(0)).not.toContain("<td>0</td>");
  rows[1].claims.btc = 1n;
  expect(render(2)).toContain("BTC claimable");
  expect(render(2)).not.toContain("No pending mining claims");
});

it("disables funding on a missing or stale quote and preserves one lamport at the boundary", async () => {
  const q = { balance: 66559600n, rent: 6509600n, fees: 50000n, reserve: 0n };
  expect(fundingStatus(undefined, 60000000n).blocked).toBe(true);
  expect(fundingStatus("unavailable", 60000000n).blocked).toBe(true);
  expect(fundingStatus(q, 60000000n).blocked).toBe(false);
  expect(fundingStatus(q, 60000001n).short).toBe(1n);
  expect(fundingSOL(1n)).toBe("0.000000001");
  expect(fundingSOL(1000000000n)).toBe("1");
  expect(fundingSOL(66559600n)).toBe("0.0665596");
  const core = {
    request: vi.fn().mockResolvedValue({
      walletId: "0",
      cluster: "devnet",
      roundSlot: 2455,
      balanceLamports: "1000000000",
      rentLamports: "0",
      feeLamports: "50000",
      reserveLamports: "0",
    }),
  };
  await expect(fetchFunding(core, "devnet", "0", 2456, 5, 1)).rejects.toThrow(
    /verify wallet funding/,
  );
});

it("keeps wallet funding holds visible alongside prior reveals, then removes them on recovery", () => {
  const s = {
    status: "active",
    roundsPlayed: 1,
    roundsCount: 3,
    fundingHold: { roundSlot: 23, shortLamports: "1569600", retryAt: 123 },
  } as Parameters<typeof sessionExecutionStatus>[0];
  expect(sessionExecutionStatus(s, 23, true)).toBe(
    "active · 1/3 · #23 · Wallet short 0.0015696 SOL",
  );
  expect(sessionExecutionStatus({ ...s, status: "paused" }, 23, true)).toBe(
    "paused · 1/3",
  );
  expect(
    sessionExecutionStatus(
      { ...s, fundingHold: undefined, roundsPlayed: 2 },
      23,
      true,
    ),
  ).toBe("active · 2/3");
  const closed = {
    ...s,
    status: "closed",
    fundingHold: undefined,
    lastLowSolRound: 24,
  };
  expect(sessionExecutionStatus(closed, 25, true)).toBe(
    "Skipped #24 · Low SOL",
  );
  expect(sessionExecutionStatus(closed, 26, false)).toBe("");
});

const trend = [500, 1000, 1500, 4500, 2500];
it("fits the 0.06 SOL Trend draft without changing its budget or dropping coverage", () => {
  const b = computeMiningBudget({
    depositInput: "0.06",
    weightsBps: trend,
    roundsCount: 1,
  });
  expect(b.valid).toBe(false);
  expect(b.allocationsLamports?.[0]).toBe(3000000n);
  const adjusted = fitAllocationWeightsToBudget(trend, 60000000n);
  expect(adjusted).toEqual([1667, 1667, 1667, 3214, 1785]);
  expect(trend).toEqual([500, 1000, 1500, 4500, 2500]);
  expect(allocateLamportsToRanges(60000000n, adjusted)).toEqual([
    10002000n,
    10002000n,
    10002000n,
    19284000n,
    10710000n,
  ]);
  expect(fitAllocationWeightsToBudget(adjusted, 60000000n)).toEqual(adjusted);
});
it("keeps zero ranges off and meets the signer minimum at basis point boundaries", () => {
  for (const weights of [
    trend,
    wide,
    [4000, 1000, 0, 1000, 4000],
    [0, 0, 3333, 3333, 3334],
  ]) {
    for (const amount of [
      10000000n,
      19999999n,
      20000000n,
      29999999n,
      30000000n,
      30003001n,
      49999999n,
      50000000n,
      60000000n,
      200000000n,
    ]) {
      const fitted = fitAllocationWeightsToBudget(weights, amount);
      expect(fitted.reduce((a, b) => a + b, 0)).toBe(10000);
      expect(computeMinPerRoundLamports(fitted)).toBeLessThanOrEqual(amount);
      const minBps = (100000000000n + amount - 1n) / amount;
      expect(fitted.filter(Boolean)).toHaveLength(
        Math.min(weights.filter(Boolean).length, Number(10000n / minBps)),
      );
      expect(fitted.every((w, i) => w === 0 || weights[i] > 0)).toBe(true);
      if (computeMinPerRoundLamports(weights) <= amount)
        expect(fitted).toEqual(weights);
    }
  }
});

it("previews an explicit draft-only action, discloses removed legs and never edits presets", () => {
  const onApply = vi.fn();
  const render = (deposit: bigint, weights = trend) =>
    renderToStaticMarkup(
      createElement(MineAllocationFit, {
        weights,
        deposit,
        rounds: 1,
        disabled: false,
        onApply,
      }),
    );
  const html = render(60000000n);
  expect(html).toContain("32.14%");
  expect(html).toContain("0.019284 SOL");
  expect(html).toContain('type="button"');
  expect(html).toContain("Apply to draft");
  expect(html).not.toContain("Removes");
  expect(render(40000000n)).toContain("Removes A");
  expect(render(9999999n)).toBe("");
  expect(render(60000000n, wide)).toBe("");
  expect(onApply).not.toHaveBeenCalled();
  const proposal = suggestAllocation(trend, 60000000n, 1)!;
  expect(draftAllocationPreset(proposal.weights, DEFAULT_PRESETS).id).toBe(
    "custom",
  );
  expect(
    draftAllocationPreset(
      suggestAllocation(trend, 50000000n, 1)!.weights,
      DEFAULT_PRESETS,
    ).id,
  ).toBe("wide");
  expect(DEFAULT_PRESETS.find((p) => p.id === "trend-up")!.bucketsBps).toEqual(
    trend,
  );
  expect(DEFAULT_PRESETS.find((p) => p.id === "custom")!.bucketsBps).toEqual(
    wide,
  );
});

it("leaves valid rolling schedules and unrepairable inputs alone", () => {
  expect(suggestAllocation(wide, 60000000n, 3)).toBeNull();
  expect(suggestAllocation(trend, 19999999n, 2)).toBeNull();
  expect(suggestAllocation(trend, 60000000n, 0)).toBeNull();
  expect(suggestAllocation([0, 0, 0, 0, 0], 60000000n, 1)).toBeNull();
  expect(suggestAllocation([0, 0, 0, -1, 10001], 60000000n, 1)).toBeNull();
  const fit = suggestAllocation(trend, 120000001n, 2)!;
  expect(fit.perRound).toBe(60000000n);
  expect(fit.amounts.reduce((a, b) => a + b, 0n)).toBe(fit.perRound);
  expect(
    computeMiningBudget({
      depositInput: "0.120000001",
      weightsBps: fit.weights,
      roundsCount: 2,
    }),
  ).toMatchObject({
    valid: true,
    splitFloored: false,
    totalTurnoverLamports: 120000000n,
  });
});

it("reviews the smallest split wallet, rejects changed amounts or weights and preserves policy limits", () => {
  const pair = wallets.slice(0, 2);
  const rows = planWallets(pair, "0.120000001", true, trend, 1, false);
  expect(rows.every((r) => r.error)).toBe(true);
  const adjusted = suggestAllocation(trend, rows[1].deposit, 1)!.weights;
  const planned = planWallets(pair, "0.120000001", true, adjusted, 1, false);
  expect(planned.map((r) => r.error)).toEqual([undefined, undefined]);
  expect(planned.map((r) => r.perRound)).toEqual([60000001n, 60000000n]);
  expect(reviewedBatchWeights(planned, trend, 1, adjusted)).toEqual(adjusted);
  expect(() => reviewedBatchWeights(planned, trend, 1, wide)).toThrow(/split/);
  expect(() => reviewedBatchWeights(planned, trend, 2, adjusted)).toThrow(
    /split/,
  );
  expect(() =>
    reviewedBatchWeights(
      [{ ...planned[0], perRound: 50000000n }, planned[1]],
      trend,
      1,
      adjusted,
    ),
  ).toThrow(/split/);
  expect(() =>
    reviewedBatchWeights(
      planWallets(wallets.slice(0, 3), "0.120000001", true, adjusted, 1, false),
      trend,
      1,
      adjusted,
    ),
  ).toThrow(/split/);
  const blocked = planWallets(
    [{ ...pair[0], dailySpentLamports: "150000000" }, pair[1]],
    "0.120000001",
    true,
    adjusted,
    1,
    false,
  );
  expect(blocked.map((r) => r.error)).toEqual([
    "Over remaining daily limit",
    undefined,
  ]);
});

it("blocks an adjusted custom split when a wallet allows only the original preset", async () => {
  const restricted = {
    ...wallets[0],
    policy: {
      ...wallets[0].policy,
      mining: { ...wallets[0].policy.mining!, allowedStrategies: ["trend-up"] },
    },
  };
  const pair = [restricted, wallets[1]];
  const weights = suggestAllocation(trend, 60000000n, 1)!.weights;
  const rows = planWallets(pair, "0.06", false, weights, 1, false);
  const strategy = draftAllocationPreset(
    reviewedBatchWeights(rows, trend, 1, weights),
    DEFAULT_PRESETS,
  );
  const request = vi.fn(async (path: string) => {
    if (path === "wallets") return { wallets: pair };
    if (path.startsWith("tasks?")) return { tasks: [] };
    throw Error("Unexpected request");
  });
  await expect(
    checkWalletBatch(
      { request } as unknown as Parameters<typeof checkWalletBatch>[0],
      rows,
      [2362],
      { roundSlot: 2362 } as Parameters<typeof checkWalletBatch>[3],
      strategy.id,
      () => {},
      () => {},
    ),
  ).rejects.toThrow("Strategy is outside wallet policy");
  expect(request).toHaveBeenCalledTimes(2);
});

it("keeps the accessible allocation summary and sliders exact after fitting", () => {
  const weightsBps = suggestAllocation(trend, 60000000n, 1)!.weights;
  const html = renderToStaticMarkup(
    createElement(MineAllocationCurve, { weightsBps, onRebalance: () => {} }),
  );
  expect(html).toContain(
    'aria-label="Allocation curve: A 16.67%, B 16.67%, C 16.67%, D 32.14%, E 17.85%"',
  );
  const numbers = [...html.matchAll(/aria-valuenow="([^"]+)"/g)];
  const labels = [...html.matchAll(/aria-valuetext="([^"]+)"/g)];
  expect(numbers.map((m) => Number(m[1]))).toEqual(
    weightsBps.map((w) => w / 100),
  );
  expect(labels.map((m) => m[1])).toEqual(weightsBps.map((w) => w / 100 + "%"));
});

it("pins exact recurring amounts per wallet and rejects duplicate keys and over-budget members", () => {
  const draft = {
    requestId: "a".repeat(32),
    maxRounds: "2",
    amounts: { 0: "0.060000001", 1: "0.07" },
  };
  const group = reviewTaskGroup(draft, wallets, wide);
  expect(group.valid).toBe(true);
  expect(group.total).toBe(130000001n);
  expect(
    group.members.map((m) => [m.walletId, m.lamports, m.policyHash]),
  ).toEqual([
    ["0", 60000001, "v1"],
    ["1", 70000000, "v1"],
  ]);
  expect(
    reviewTaskGroup(
      draft,
      [wallets[0], { ...wallets[1], publicKey: wallets[0].publicKey }],
      wide,
    ).valid,
  ).toBe(false);
  for (const value of ["0.091", "0.04", "0.0600000001", ""])
    expect(
      reviewTaskGroup(
        { ...draft, amounts: { 0: value, 1: "0.07" } },
        wallets,
        wide,
      ).valid,
    ).toBe(false);
});

it("keeps a low SOL skip on the correct member with the server's nested run shape", () => {
  const t = { id: "b", status: "active", runCount: 1 } as UniversalTask;
  const pulses = [
    { run: { taskId: "a", decisionSummary: "Committed" } },
    { run: { taskId: "b", decisionSummary: "Skipped #44 · Low SOL" } },
  ] as TaskPulse[];
  expect(memberSummary(t, pulses)).toBe("Skipped #44 · Low SOL");
  expect(memberSummary({ ...t, status: "paused" }, pulses)).toBe("paused");
  expect(memberSummary(t, [])).toBe("See run history");
});

it("continues only the unattempted suffix without recalculating the original split", () => {
  const weights = [1667, 1667, 1667, 3214, 1785];
  const members = planWallets(
    wallets.slice(0, 4),
    "0.240000001",
    true,
    weights,
    1,
    false,
  );
  const resume = remainingBatch(members, 1, weights)!;
  expect(resume.members.slice(resume.index).map((m) => m.id)).toEqual([
    "2",
    "3",
  ]);
  expect(resume.members[2].deposit).toBe(60000000n);
  expect(resume.adjusted).toEqual(weights);
  expect(remainingBatch(members, 3)).toBeNull();
  expect(remainingBatch(members, -1)).toBeNull();
});

it("submits one bound group and refuses a partial save response", async () => {
  const requestId = "a".repeat(32);
  const { members } = reviewTaskGroup(
    { requestId, maxRounds: "2", amounts: { 0: "0.06", 1: "0.07" } },
    wallets,
    wide,
  );
  const request = vi.fn().mockResolvedValue({
    tasks: [
      {
        swarmGroupId: "mine_" + requestId,
        executionBinding: { walletHandle: "@wallet:0" },
        constraints: { maxSpendLamports: 60000000 },
      },
    ],
  });
  const input = {
    requestId,
    members,
    name: "Pair",
    weightsBps: wide,
    strategyId: "wide",
    totalLamports: 130000000,
    maxRounds: 2,
    budgetLamports: 260000000,
    scheduleKind: "continuous" as const,
  };
  await expect(
    createMiningTaskGroup(
      { request } as unknown as Parameters<typeof createMiningTaskGroup>[0],
      input,
      "review",
    ),
  ).rejects.toThrow("Check the saved wallet tasks");
  expect(request).toHaveBeenCalledTimes(1);
  expect(request).toHaveBeenCalledWith(
    "tasks/mining-group",
    "POST",
    input,
    undefined,
    { "X-Fased-Step-Up": "review" },
  );
});

it("caps every member at the smaller of whole group rounds and the exact shared budget", () => {
  const draft = {
    requestId: "a".repeat(32),
    maxRounds: "2",
    amounts: { 0: "0.06", 1: "0.06" },
  };
  const check = (budget?: string, maxRounds = "2") =>
    reviewTaskGroup({ ...draft, maxRounds, budget }, wallets, wide);
  expect(check()).toMatchObject({
    valid: true,
    rounds: 2,
    spend: 240000000n,
    budgetInput: "0.24",
  });
  expect(check("0.239999999")).toMatchObject({
    valid: true,
    rounds: 1,
    spend: 120000000n,
  });
  expect(check("0.24", "8").rounds).toBe(2);
  expect(check("0.48", "1").rounds).toBe(1);
  for (const invalid of ["", "0", "-1", "1e2", "1.5", "9007199254740992"])
    expect(check("0.24", invalid).valid).toBe(false);
  for (const invalid of ["", "0.119999999", "0.2400000001", "abc", "1e1"])
    expect(check(invalid).valid).toBe(false);
  expect(
    taskRoundProgress({
      miningRounds: 1,
      runCount: 500,
      constraints: {
        miningMaxRounds: 8,
        miningBudgetLamports: 240000000,
        miningGroupLamports: 120000000,
      },
    } as UniversalTask),
  ).toBe("1/2 funded");
});

it("keeps expired principal out of spendable amounts and shows pending before completion", () => {
  const t = {
    status: "completed",
    constraints: { miningBudgetLamports: 240000000 },
    miningProgress: {
      firstRound: 1,
      lastRound: 2,
      confirmedLamports: 180000000,
      pendingLamports: 0,
      remainingLamports: 60000000,
      expiredLamports: 60000000,
      availableLamports: 0,
      state: "completed",
      skippedRounds: 1,
      reason: "Low SOL",
    },
  } as UniversalTask;
  const html = renderToStaticMarkup(createElement(GroupBudget, { task: t }));
  expect(html).toContain("0.18 SOL");
  expect(html).toContain("Expired or unused</dt><dd>0.06 SOL");
  expect(html).toContain("Available for scheduled entries</dt><dd>0 SOL");
  expect(memberSummary(t, [])).toContain("Low SOL");
  t.miningProgress!.pendingRound = 2;
  expect(memberSummary(t, [])).toContain("Awaiting confirmation");
});
it("treats group fees and rent as separate exact limits", () => {
  const draft = {
    requestId: "c".repeat(32),
    maxRounds: "2",
    amounts: { 0: "0.06", 1: "0.06" },
    feeLimit: "0.000100001",
    rentLimit: "0.008000002",
  };
  expect(reviewTaskGroup(draft, wallets, wide)).toMatchObject({
    valid: true,
    feeLimit: 100001,
    rentLimit: 8000002,
    spend: 240000000n,
  });
  for (const value of ["-1", "0", "1e-3", "0.1000000001"])
    expect(
      reviewTaskGroup({ ...draft, feeLimit: value }, wallets, wide).valid,
    ).toBe(false);
});

it("sums wallet-level lamports over whole funded rounds, including adjusted Trend Up", () => {
  const weights = [1667, 1667, 1667, 3214, 1785];
  const review = reviewTaskGroup(
    {
      requestId: "b".repeat(32),
      maxRounds: "2",
      amounts: { 0: "0.06", 1: "0.06" },
      budget: "0.24",
    },
    wallets,
    weights,
  );
  const { members, all } = projectedMembers(review, weights, {
    innerBps: 5,
    outerBps: 20,
  });
  expect(members).toHaveLength(2);
  expect(all).toHaveLength(5);
  for (const s of all)
    expect(
      Math.round(Number(s.back) * 1e9) + Math.round(Number(s.deduction) * 1e9),
    ).toBe(240000000);
  expect(Number(all[2].back)).toBe(2 * Number(members[0].flat?.back));
});

it("requires a fresh review when the target changes during wallet selection", () => {
  const html = renderToStaticMarkup(
    createElement(MineWalletBatch, {
      core: { request: vi.fn() },
      wallets,
      initial: wallets[0].id,
      amount: "0.06",
      weights: wide,
      slots: [2740],
      consecutive: false,
      onClose: vi.fn(),
      onSchedule: vi.fn(),
      busy: false,
      results: {},
      reviewChanged: true,
    }),
  );
  expect(html).toContain("Review expired");
  expect(html).not.toContain("Schedule 1 wallet");
});

it("binds Overview, single and batch sessions to the selected wallet without promoting its policy", () => {
  const w = wallets[0];
  const enabled = {
    ...w,
    handle: "handle",
    policy: {
      ...w.policy,
      mining: {
        ...w.policy.mining!,
        allowPasswordlessSessions: true,
        autoClaim: false,
      },
    },
  };
  expect(sessionWalletBinding(enabled, "devnet")).toEqual({
    walletId: w.id,
    walletHandle: "handle",
    cluster: "devnet",
    sessionPolicyHash: "v1",
    autoClaim: false,
  });
  expect(
    sessionWalletBinding(wallets[1], "devnet").sessionPolicyHash,
  ).toBeUndefined();
  for (const wrong of [
    undefined,
    { ...enabled, rpc: { ...enabled.rpc!, cluster: "mainnet-beta" } },
    { ...enabled, rpc: { ...enabled.rpc!, configured: false } },
    { ...enabled, policy: { ...enabled.policy, mining: undefined } },
    { ...enabled, policy: { ...enabled.policy, frozen: true } },
    { ...enabled, policy: { ...enabled.policy, draining: true } },
    { ...enabled, policy: { ...enabled.policy, archived: true } },
  ]) {
    expect(() => sessionWalletBinding(wrong, "devnet")).toThrow(
      /wallet changed/,
    );
  }
  expect(() => sessionWalletBinding(enabled, "mainnet-beta")).toThrow();
});
