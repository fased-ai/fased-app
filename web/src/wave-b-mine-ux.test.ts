import {
  chartBarsForInterval,
  miningSourceInterval,
} from "./pages/mine/mine-chart-bars";
import {
  miningOverlay,
  miningBounds,
  positionText,
} from "./pages/mine/mine-chart-overlay";
import { liveMiningQuote } from "./pages/mine/mine-format";
import {
  livePositionExample,
  priceRange,
} from "./vendor/wen-mining/retail-priced-round.mjs";
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { filterRoleMiningWallets } from "./wen-mining";
import type { SolanaWallet } from "./wallets";

function makeMiningWallet(
  id: string,
  overrides: Partial<SolanaWallet["policy"]> = {},
): SolanaWallet {
  return {
    id,
    handle: id,
    name: id,
    custody: "native_signer",
    role: "mining",
    publicKey: `Pubkey_${id}`,
    policy: {
      version: 1,
      policyHash: "h1",
      role: "mining",
      frozen: false,
      approvalMode: "bounded_auto",
      operations: [],
      programs: [],
      destinations: [],
      solCap: {
        asset: "SOL",
        decimals: 9,
        maxPerTxRaw: "500000000",
        maxDailyRaw: "5000000000",
      },
      tokenCaps: [],
      maxSlippageBps: 100,
      mining: {
        cluster: "devnet",
        maxSolPerRoundLamports: "500000000",
        maxDailySolLamports: "5000000000",
        allowedStrategies: ["wide"],
        autoClaim: true,
      },
      ...overrides,
    },
    policyAcknowledged: true,
    connections: {
      agentIds: [],
      defaultAgentWallet: false,
      allowTradeManual: false,
      allowTradeBots: false,
      allowedVenues: [],
      skillGrants: [],
    },
    rpc: { configured: true, cluster: "devnet", version: 1 },
    dailySpentLamports: "0",
    dailyReservedLamports: "0",
    createdAt: 1,
    updatedAt: 1,
  };
}

describe("Wave B: #mine wallet UX and multi-wallet safety contracts", () => {
  it("never substitutes Devnet for an unverified or mismatched RPC", () => {
    const wallet = makeMiningWallet("miner");
    for (const cluster of ["", "custom", "unknown", "mainnet-beta"]) {
      const other = { ...wallet, rpc: { ...wallet.rpc, cluster } };
      expect(filterRoleMiningWallets([other], "devnet")).toEqual([]);
      expect(filterRoleMiningWallets([other], "mainnet-beta")).toEqual([]);
    }
    expect(filterRoleMiningWallets([wallet], "custom")).toEqual([]);
    expect(
      filterRoleMiningWallets(
        [{ ...wallet, rpc: { ...wallet.rpc, configured: false } }],
        "devnet",
      ),
    ).toEqual([]);
  });

  it("excludes archived mining wallets while keeping active and draining wallets", () => {
    const filtered = filterRoleMiningWallets(
      [
        makeMiningWallet("active-1"),
        makeMiningWallet("draining-1", { draining: true }),
        makeMiningWallet("archived-1", { archived: true }),
      ],
      "devnet",
    );
    expect(filtered.map((w) => w.id)).toEqual(["active-1", "draining-1"]);
  });

  it("removes internal flags, RPC form, and wallet switcher from #mine Limits modal while keeping Stake auto-stake toggle", () => {
    const mineSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    const stakeSrc = readFileSync(
      new URL("./pages/mine/MineStakePage.tsx", import.meta.url),
      "utf8",
    );

    expect(mineSrc).not.toContain("Active Mining Wallet");
    expect(mineSrc).not.toContain("Devnet Program Profile");
    expect(mineSrc).not.toContain("Backup round settlement");
    expect(mineSrc).not.toContain("Enable Mainnet mining");
    expect(mineSrc).toContain('approvalMode: "bounded_auto"');
    expect(mineSrc).toContain("autoConfirmManual: true");
    // Editing limits or auto-stake must preserve the wallet's explicit opt-out.
    expect(mineSrc).not.toContain("autoClaim: true");
    expect(mineSrc).toContain(
      "autoClaim: activeWallet?.policy.mining?.autoClaim ?? true",
    );
    expect(mineSrc).toContain("autoClaim: mp?.autoClaim ?? true");
    expect(mineSrc).toContain('fetchMiningStopPreflight(core, cluster, "")');
    expect(stakeSrc).toContain("Auto-stake claimed WENSAT");
  });

  it("dispatches multi-round and scheduled composer sessions with mode auto so SelfKeeper executes them", () => {
    const mineSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    const matches = [
      ...mineSrc.matchAll(
        /createMiningSession\([\s\S]{0,450}?mode:\s*"([^"]+)"/g,
      ),
    ].map((m) => m[1]);
    expect(matches.length).toBeGreaterThanOrEqual(2);
    expect(matches.every((mode) => mode === "auto")).toBe(true);
  });
});

it("prices WEN entries using the oracle open, preserving fractional basis points", () => {
  const entries = Array.from({ length: 5 }, (_, range) => ({
    range,
    lamports: "12000000",
  }));
  expect(priceRange(10000, 10004.99, 5, 20)).toBe(2);
  expect(priceRange(10000, 10005, 5, 20)).toBe(3);
  expect(livePositionExample(entries, 5, 20, 48000, 48057.6)).toMatchObject({
    sol: "0.05544",
    deductionSol: "0.00456",
  });
  expect(livePositionExample(entries, 5, 20, 48000, null)).toBeNull();
  expect(livePositionExample(undefined, 5, 20, 48000, 48057.6)).toBeNull();
});

it("withholds a live position quote after cutoff or when the sample belongs to another race", () => {
  const start = Math.floor(Date.now() / 1000) - 120;
  const round = {
    liveRaceStartSec: start,
    liveRaceEndSec: start + 600,
    liveOracleOpenUsd: 48000,
    markPriceUsd: 48057.6,
  };
  expect(liveMiningQuote(round, start * 1000, true)).toBe(48057.6);
  expect(liveMiningQuote(round, start * 1000 - 1, true)).toBeNull();
  expect(liveMiningQuote(round, start * 1000, false)).toBeNull();
  expect(
    liveMiningQuote(
      { ...round, liveRaceEndSec: start + 60 },
      start * 1000,
      true,
    ),
  ).toBeNull();
});

it("matches mining tasks to the active network and wallet without claiming unbound tasks", async () => {
  const { miningTaskScope } = await import("./wen-mining");
  const scope = (walletHandle?: string, cluster?: string) =>
    miningTaskScope({ walletHandle, cluster }, "devnet", "w1", "worker");
  expect(scope("worker", "devnet")).toBe("selected");
  expect(scope("@wallet:w1", "devnet")).toBe("selected");
  expect(scope("@wallet:w2", "devnet")).toBe("other");
  expect(scope("w1", "devnet")).toBe("selected");
  expect(scope("worker", "mainnet-beta")).toBe("other");
  expect(scope("w2", "devnet")).toBe("other");
  expect(scope(undefined, "devnet")).toBe("unbound");
  expect(scope("w1")).toBe("unbound");
  expect(
    miningTaskScope({ walletHandle: "w1", cluster: "devnet" }, "devnet", ""),
  ).toBe("other");
});

it("snaps trend anchors only to nearby, visible OHLC points", async () => {
  const { snapMiningPrice } = await import("./pages/mine/mine-format");
  const candle = { open: 100, high: 105, low: 95, close: 101 };
  expect(snapMiningPrice(100.8, candle, (p) => p * 10)).toBe(101);
  expect(snapMiningPrice(103, candle, (p) => p * 10)).toBe(103);
  expect(snapMiningPrice(100.8, candle, () => null)).toBe(100.8);
  expect(snapMiningPrice(102, undefined, (p) => p)).toBe(102);
});

it("restores #2313 exact principal and paid fallback without inferring fees or claims", async () => {
  const { archivePosition, miningTaskBudget, positionStage } =
    await import("./pages/mine/mine-format");
  const row = {
    completePrincipal: true,
    entries: 5,
    stakeLamports: "60000000",
    returnedLamports: "55440000",
    fallbackPaidLamports: "3240000",
    rangeStakeLamports: Array(5).fill("12000000"),
  };
  const { aggregatePastRounds } = await import("./pages/mine/MineRecordsPanel");
  const archived = {
    ...row,
    roundSlot: 2313,
    start: 10,
    moveBps: 12,
    rangeInnerBps: 5,
    rangeOuterBps: 20,
    stakeSol: 0.06,
    returnedSol: 0.05544,
    exactHits: 1,
    satAwarded: 0,
    btcAwarded: 0,
  };
  expect(aggregatePastRounds([], [], 2315, [archived])).toMatchObject([
    {
      committedLamports: 60000000n,
      solReturnLamports: 58680000n,
      archive: {
        returnedLamports: "55440000",
        fallbackPaidLamports: "3240000",
      },
      hasUnclaimed: false,
    },
  ]);
  expect(
    aggregatePastRounds([], [], 2315, [
      { ...archived, completePrincipal: false },
    ]),
  ).toHaveLength(0);
  const leg = {
    roundSlot: 2313,
    shardId: 0,
    page: 0,
    entryRow: 0,
    entriesMask: 1,
    selection: 0,
    selectionCode: "A",
    solLamports: "10800000",
    satAtoms: "0",
    vestedSatAtoms: "0",
    btcAtoms: "0",
    solClaimed: false,
    btcClaimed: true,
    stakedSol: 0.012,
  };
  expect(
    aggregatePastRounds([leg], [], 2315, [archived, archived]),
  ).toMatchObject([
    {
      committedLamports: 60000000n,
      solReturnLamports: 58680000n,
      archive: {
        returnedLamports: "55440000",
        fallbackPaidLamports: "3240000",
      },
      solUnclaimedLamports: 10800000n,
      hasUnclaimed: true,
    },
  ]);
  const commit = {
    id: "test",
    walletId: "wallet",
    cluster: "devnet",
    kind: "commit",
    status: "confirmed",
    roundSlot: 2313,
    createdAt: 10,
    amountSol: 0.06,
  };
  expect(aggregatePastRounds([], [commit], 2314)).toEqual([]);
  expect(
    aggregatePastRounds(
      [],
      [commit, { ...commit, kind: "claim_sol", status: "pending" }],
      2315,
    ),
  ).toEqual([]);
  const result = archivePosition(row);
  expect(result).toMatchObject({
    committedSol: "0.06",
    solReturned: "0.05544",
    fallbackSol: "0.00324",
    changeBeforeFees: "−0.00132",
    rangeSol: Array(5).fill("0.012"),
  });
  expect(result).not.toHaveProperty("hasUnclaimed");
  expect(result).not.toHaveProperty("netSol");
  expect(archivePosition({ ...row, completePrincipal: false })).toBeNull();
  expect(archivePosition({ ...row, rangeStakeLamports: ["1"] })).toBeNull();
  expect(
    archivePosition({ ...row, rangeStakeLamports: Array(5).fill("10000000") }),
  ).toBeNull();
  expect(positionStage(2313, 2313, 200, 199)).toBe("live");
  expect(positionStage(2313, 2313, 200, 200)).toBe("settling");
  expect(positionStage(2313, 2314, 800, 300)).toBe("settling");
  expect(positionStage(2315, 2314, 800, 300)).toBe("queued");
  expect(miningTaskBudget("0.06")).toBe(60000000);
  for (const invalid of [
    "0.009",
    "",
    "1e6",
    "1.0000000001",
    "-1",
    "123456789012",
  ])
    expect(miningTaskBudget(invalid)).toBeNull();
});

it("keeps an explicit mining wallet per network and avoids a draining default", async () => {
  const { preferredMiningWallet } = await import("./wen-mining");
  const old = makeMiningWallet("old", { draining: true }),
    active = makeMiningWallet("second"),
    next = makeMiningWallet("third");
  const wallets = [
    old,
    makeMiningWallet("frozen", { frozen: true }),
    active,
    next,
  ];
  expect(preferredMiningWallet(wallets, "devnet", "")).toBe("second");
  expect(preferredMiningWallet(wallets, "devnet", "third")).toBe("third");
  expect(preferredMiningWallet(wallets, "devnet", "old")).toBe("old");
  expect(preferredMiningWallet(wallets, "devnet", "removed")).toBe("second");
  // A stale saved preference may fall back on startup, an open draft may not.
  expect(preferredMiningWallet(wallets, "devnet", "second", "removed")).toBe(
    "",
  );
  expect(preferredMiningWallet(wallets, "devnet", "second", "third")).toBe(
    "third",
  );
  expect(preferredMiningWallet([old], "devnet", "")).toBe("old");
  expect(
    preferredMiningWallet(
      [makeMiningWallet("hidden", { archived: true })],
      "devnet",
      "hidden",
    ),
  ).toBe("");
});
it("never announces entry open during observation or rollover", async () => {
  const { roundEntryHint } = await import("./pages/mine/RoundCountdown");
  expect(roundEntryHint("COMMIT", 61, 2318)).toBe("Entry open for #2318");
  for (const [phase, seconds] of [
    ["OBSERVE", 24],
    ["COMMIT", 0],
    ["REVEAL", 55],
    ["SETTLING", 64],
  ] as const)
    expect(roundEntryHint(phase, seconds, 2318)).not.toContain("open");
});

it("keeps parallel sessions separate and only offers other runnable mining wallets", async () => {
  const { miningReplacements, walletSessions } = await import("./wen-mining");
  const current = makeMiningWallet("one", { draining: true });
  const other = makeMiningWallet("two");
  const wallets = [
    current,
    other,
    makeMiningWallet("three"),
    makeMiningWallet("old", { archived: true }),
    makeMiningWallet("blocked", { frozen: true }),
    makeMiningWallet("leaving", { draining: true }),
    {
      ...other,
      id: "wrong",
      rpc: { ...other.rpc, cluster: "mainnet-beta" as const },
    },
    { ...other, id: "vault", role: "vault" as const },
  ];
  expect(miningReplacements(wallets, "devnet", "one").map((w) => w.id)).toEqual(
    ["two", "three"],
  );
  expect(miningReplacements(wallets, "devnet", "two").map((w) => w.id)).toEqual(
    ["three"],
  );
  const sessions = ["one", "two", ""].map((walletId) => ({
    walletId,
    cluster: "devnet",
  }));
  sessions.push({ walletId: "one", cluster: "mainnet-beta" });
  expect(walletSessions(sessions, "devnet", "one")).toEqual([sessions[0]]);
  expect(walletSessions(sessions, "devnet", "two")).toEqual([sessions[1]]);
  expect(walletSessions(sessions, "devnet", "")).toEqual([]);
});

it("clips round layers to their own BTC window and keeps chart data in seconds", async () => {
  const { studioPlots } = await import("./pages/mine/mine-studio-plots");
  const bars = [0, 60, 120, 660].map((time) => ({
    time,
    open: 100,
    high: 100,
    low: 100,
    close: 100,
    volume: 2,
  }));
  const round = {
    liveRaceStartSec: 60,
    liveRaceEndSec: 660,
    liveOracleOpenUsd: 100,
    liveRaceInnerBps: 5,
    liveRaceOuterBps: 20,
  };
  const plots = studioPlots(bars, ["Ranges"], round);
  expect(plots).toHaveLength(5);
  expect(plots[2].values).toEqual([null, 100, 100, null]);
  expect(plots[0].values[1]).toBeCloseTo(99.8);
  expect(plots[4].values[1]).toBeCloseTo(100.2);
  expect(
    studioPlots(bars, ["Ranges"], { ...round, liveOracleOpenUsd: 0 }),
  ).toHaveLength(0);
  expect(
    studioPlots(bars, ["Ranges"], { ...round, liveRaceEndSec: 60 }),
  ).toHaveLength(0);
  expect(studioPlots(bars, ["EMA 9/21"], round)).toHaveLength(2);
});

it("places live positions before settled history, preserves overlaps and never invents range A", async () => {
  const { layoutMinePositions, positionLabel } =
    await import("./pages/mine/mine-position-layout");
  const base = {
    time: 100,
    roundSlot: 10,
    kind: "settled" as const,
    winningRange: 1,
    committedSol: "0.06",
  };
  const live = {
    ...base,
    roundSlot: 11,
    kind: "live" as const,
    winningRange: null,
    ranges: [0, 1, 2, 3, 4],
  };
  const pins = layoutMinePositions([base, live], () => 175, 260, 180);
  expect(pins.map((p) => p.slot)).toEqual([11, 10]);
  expect(pins[0].y).not.toBe(pins[1].y);
  expect(pins.every((p) => p.x >= 0 && p.x + p.width <= 260 - 56)).toBe(true);
  expect(positionLabel(live)).toContain("Wide");
  expect(positionLabel({ ...live, ranges: undefined })).not.toContain(" · A");
  expect(positionLabel(base)).toContain("B");
  expect(layoutMinePositions([base], () => null, 400, 200)).toEqual([]);
  expect(layoutMinePositions([base], () => 25, 90, 100)).toEqual([]);
});

it("routes Mainnet by explicit wallet identity and rejects missing, stale or mismatched proofs", async () => {
  const { mainnetPins, verifiedMainnetSelection, networkWallets } =
    await import("./pages/mine/mine-network");
  const mf = {
    pinned: true,
    compatible: true,
    mainnetStatus: "active",
    mainnetProgramId: "program",
    mainnetLedgerId: "ledger",
    mainnetElfSha256: "a".repeat(64),
    sequence: 2,
    expiresAt: 200,
    devnetProgramId: "dev",
  };
  const wallet = {
    id: "one",
    role: "mining",
    custody: "native_signer",
    rpc: { configured: true, cluster: "mainnet-beta" },
    policy: {
      mining: {
        cluster: "mainnet-beta",
        allowMainnet: true,
        programId: "program",
        ledgerId: "ledger",
        expectedElfSha256: "a".repeat(64),
      },
    },
  } as unknown as import("./wallets").SolanaWallet;
  const st = {
    mainnetEnabled: true,
    verifiedWalletId: "one",
    cluster: "mainnet-beta",
    round: {
      cluster: "mainnet-beta",
      programId: "program",
      ledgerId: "ledger",
      bpfVerified: true,
      deployedSha256: "a".repeat(64),
    },
  } as unknown as import("./wen-mining").MiningStatus;
  expect(networkWallets([wallet], "devnet")).toHaveLength(0);
  expect(networkWallets([wallet], "mainnet-beta")).toHaveLength(1);
  expect(mainnetPins({ ...mf, mainnetStatus: "pending" }, 100)).toBeNull();
  expect(mainnetPins({ ...mf, compatible: false }, 100)).toBeNull();
  expect(mainnetPins(mf, 200)).toBeNull();
  expect(verifiedMainnetSelection(st, mf, wallet, 100)).toBe(true);
  expect(
    verifiedMainnetSelection(
      st,
      mf,
      {
        ...wallet,
        rpc: { ...wallet.rpc, cluster: "devnet" },
      },
      100,
    ),
  ).toBe(false);
  for (const changed of [
    { programId: "other" },
    { ledgerId: "other" },
    { expectedElfSha256: "b".repeat(64) },
  ]) {
    expect(
      verifiedMainnetSelection(
        st,
        mf,
        {
          ...wallet,
          policy: {
            ...wallet.policy,
            mining: { ...wallet.policy.mining!, ...changed },
          },
        },
        100,
      ),
    ).toBe(false);
  }
  expect(
    verifiedMainnetSelection(
      { ...st, verifiedWalletId: "two" },
      mf,
      wallet,
      100,
    ),
  ).toBe(false);
  expect(
    verifiedMainnetSelection(
      st,
      { ...mf, mainnetElfSha256: "b".repeat(64) },
      wallet,
      100,
    ),
  ).toBe(false);
  expect(
    verifiedMainnetSelection({ ...st, mainnetEnabled: false }, mf, wallet, 100),
  ).toBe(false);
});

it("keeps the signing action off the phone Chart and Activity views", () => {
  const source = readFileSync(
    new URL("./pages/MineWorkspace.tsx", import.meta.url),
    "utf8",
  );
  const bar = source.indexOf('className="mine-mobile-action"');
  expect(bar).toBeGreaterThan(0);
  expect(source.slice(bar - 150, bar)).toMatch(
    /mobileView === "mine" && composerTab === "mine"/,
  );
});

it("previews the whole Wide allocation per round before signing", async () => {
  const { flatRoundOutcome } = await import("./pages/mine/MineOutcome");
  const { computeMiningBudget } = await import("./pages/mine/mine-budget");
  const wide = {
    weightsBps: [2000, 2000, 2000, 2000, 2000],
    depositInput: "0.06",
    roundsCount: 1,
    consecutive: false,
  };
  const budget = computeMiningBudget(wide);
  expect(flatRoundOutcome(budget, 5, 20)).toEqual({
    back: "0.05574",
    deduction: "0.00426",
  });
  expect(
    flatRoundOutcome(
      computeMiningBudget({ ...wide, depositInput: "0.12", roundsCount: 2 }),
      5,
      20,
    ),
  ).toEqual(flatRoundOutcome(budget, 5, 20));
  expect(flatRoundOutcome({ ...budget, valid: false }, 5, 20)).toBeNull();
  expect(flatRoundOutcome(budget, 12, 15)).toBeNull();
});

it("keeps #2350 individual stakes exact and distinguishes entries from wallets", async () => {
  const { entryCountLabel, formatRetailAmount } =
    await import("./pages/mine/mine-format");
  expect(entryCountLabel(1)).toBe("1 entry");
  expect(entryCountLabel(10)).toBe("10 entries");
  expect(formatRetailAmount(12000000n, 9)).toBe("0.012");
  const records = readFileSync(
    new URL("./pages/mine/MineRecordsPanel.tsx", import.meta.url),
    "utf8",
  );
  expect(records).toMatch(/formatRetailAmount\(entry\.amountLamports, 9\)/);
  const { commitReceipt } = await import("./pages/mine/mine-workspace-helpers");
  expect(commitReceipt({ state: "broadcast" }, 2350).title).toBe(
    "Submitted Round #2350 · Pending",
  );
  expect(commitReceipt({ state: "confirmed" }, 2350).title).toBe(
    "Entered Round #2350",
  );
  expect(commitReceipt(undefined, 2350).title).not.toContain("Entered");
});

it("uses the Trade chart directly without a second toolbar or execution callbacks", () => {
  const view = readFileSync(
    new URL("./pages/MineWorkspace.tsx", import.meta.url),
    "utf8",
  );
  const pane = readFileSync(
    new URL("./pages/mine/MineTradeChart.tsx", import.meta.url),
    "utf8",
  );
  expect(view).not.toMatch(/mine-chart-mode|studioTabs|toggleStudio/);
  expect(pane).toContain('from "../../components/trade/ChartTile"');
  expect(pane).toContain("<ChartTile");
  expect(pane).toContain("streamClient={streamClient}");
  expect(pane).toContain("labScripts={scripts}");
  expect(view).not.toContain('aria-label="Mining tasks"');
  expect(pane).toContain("showSymbolPicker={false}");
  expect(pane).toContain("marketSeries=");
  expect(pane).not.toMatch(
    /readChartVenue|getTradeState|listUniversalTasks|selectedAccount/,
  );
  expect(pane).toContain("intelEvents={events}");
  expect(pane).toContain("onOpenUploadData={setUploadTarget}");
  expect(pane).toContain("<HistoricalUploadModal");
  const css = readFileSync(
    new URL("./pages/mine/MineTradeChart.css", import.meta.url),
    "utf8",
  );
  expect(css).toMatch(/\.trade-tile-canvas\s*\{[^}]*min-width: 0/);
  expect(css).toMatch(/\.trd-chart-footer\s*\{[^}]*flex-wrap: wrap/);
  expect(pane).not.toMatch(
    /onQuickSide=|onApplyModifyLine=|submitTradeOrder|FasedChartAdapter|<header|<footer/,
  );
});

it("builds Satcoin intervals from the recorder only and never fills gaps with synthetic candles", () => {
  const bar = {
    time: 1800,
    open: 100,
    high: 101,
    low: 99,
    close: 100.1,
    volume: 5,
  };
  expect(miningSourceInterval("3m")).toBe("1m");
  expect(miningSourceInterval("30m")).toBe("5m");
  expect(miningSourceInterval("8h")).toBe("1h");
  expect(
    chartBarsForInterval(
      [
        bar,
        { ...bar, time: 1860, high: 108, close: 105 },
        { ...bar, time: 2400 },
      ],
      "3m",
    ),
  ).toEqual([
    { ...bar, high: 108, close: 105, volume: 10 },
    { ...bar, time: 2340 },
  ]);
  expect(bar.close).toBe(100.1);
  expect(
    chartBarsForInterval(
      [{ ...bar, high: NaN }, bar, { ...bar, time: 1860, close: 0 }],
      "1m",
    ),
  ).toEqual([bar]);
});

it("keeps WEN boundaries oracle-based and never labels a missing winner A", () => {
  expect(miningBounds(50000, 5, 20)).toEqual([49900, 49975, 50025, 50100]);
  expect(miningBounds(0, 5, 20)).toBeNull();
  expect(miningBounds(50000, 20, 5)).toBeNull();
  const marker = {
    time: 1800,
    roundSlot: 2350,
    kind: "settled" as const,
    committedSol: "0.06",
    winningRange: 2,
    changeBeforeFees: "−0.001236",
  };
  expect(positionText(marker)).toBe("#2350 · C · −0.001236 SOL");
  expect(positionText({ ...marker, kind: "queued", winningRange: null })).toBe(
    "#2350 · Queued · 0.06 SOL",
  );
  expect(positionText({ ...marker, winningRange: null })).not.toContain(
    "· A ·",
  );
});

it("reprojects mining labels, respects layer visibility and inspects the right round", () => {
  const clicked: number[] = [];
  const marker = {
    time: 1800,
    roundSlot: 2350,
    kind: "settled" as const,
    winningRange: 2,
    changeBeforeFees: "−0.001236",
  };
  const m = miningOverlay({
    markers: [marker],
    inspect: (id) => clicked.push(id),
  });
  const flags = { positions: true, orders: true, closed: true };
  const labels: string[] = [];
  const positions: number[] = [];
  const ctx = new Proxy(
    {
      measureText: (text: string) => ({ width: text.length === 1 ? 6 : 130 }),
      fillText: (text: string, x: number) => {
        labels.push(text);
        if (/^[A-E]$/.test(text)) positions.push(x);
      },
    },
    { get: (t, k) => Reflect.get(t, k) ?? (() => {}) },
  ) as unknown as CanvasRenderingContext2D;
  const draw = (x: number, closed: boolean, layer = m) =>
    layer.draw({
      ctx,
      w: 460,
      h: 280,
      x: (t) => x + (t - 1800) / 15,
      y: (price) => 140 + (50000 - price),
      colors: {
        text: "#fff",
        surface: "#000",
        raised: "#222",
        cyan: "#aaa",
        coral: "#bbb",
        ok: "#ccc",
        danger: "#ddd",
        warn: "#eee",
        border: "#fff",
      },
      ...flags,
      closed,
    });
  draw(120, true);
  expect(m.click(120, 50)).toBe(true);
  draw(120, false);
  expect(m.click(120, 50)).toBe(false);
  draw(-600, true);
  expect(m.click(120, 50)).toBe(false);
  expect(clicked).toEqual([2350]);
  const preview = {
    markers: [],
    weights: [2000, 2000, 2000, 2000, 2000],
    round: {
      liveRaceSlot: 2351,
      liveRaceStartSec: 2400,
      liveOracleOpenUsd: 50000,
      liveRaceEndSec: 3000,
      innerBps: 5,
      outerBps: 20,
    } as import("./wen-mining").RoundTelemetry,
  };
  labels.length = 0;
  draw(210, true, miningOverlay(preview));
  expect(labels).not.toContain("Preview");
  positions.length = 0;
  draw(330, true, miningOverlay({ ...preview, previewPrice: 50000 }));
  expect(positions.length).toBeGreaterThan(0);
  expect(Math.max(...positions) + 6).toBeLessThan(460 - 58 - 10);
  expect(labels).toEqual(
    expect.arrayContaining([
      "Preview",
      "A 20%",
      "B 20%",
      "C 20%",
      "D 20%",
      "E 20%",
    ]),
  );
  let cleared = false;
  const focus = miningOverlay({
    markers: [marker],
    focus: { roundSlot: 2350, winningRange: 2, moveBps: 0, code: "C" },
    clearFocus: () => {
      cleared = true;
    },
  });
  draw(210, true, focus);
  expect(focus.click(80, 50)).toBe(true);
  expect(cleared).toBe(true);
});
