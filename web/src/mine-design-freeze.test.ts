import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  distributionMicrobarHeights,
  rangeMicrobarColor,
  rebalanceBucketsBps,
} from "./pages/MineAllocationCurve";
import {
  classifyVolatilityRegime,
  computeMiningBudget,
  computeQuickSolChips,
  fitAllocationWeightsToBudget,
  parseSharedCurveParam,
} from "./pages/mine/mine-budget";
import {
  entryCountLabel,
  formatBtcHuman,
  liveMiningPool,
  formatSatHuman,
  formatSolHuman,
  parseDecimalToLamports,
} from "./pages/mine/mine-format";
import { aggregatePastRounds } from "./pages/mine/MineRecordsPanel";
import {
  buildRoundsCsv,
  computeObservedMinerCurveBps,
  formatSignedSol,
  normalizeLargestRemainderBps,
} from "./pages/mine/MineAssetsPage";
import {
  buildPortfolioCsv,
  computePortfolioPerformance,
  summarizePortfolioRounds,
} from "./pages/mine/MinePortfolioPage";
import {
  computeLiveBtcApyPct,
  formatApyPct,
  projectWensatStreamAt,
} from "./pages/mine/MineShareCardModal";
import {
  applyStakePercent,
  computeStakeProjection,
  computeStakingYieldSummary,
  formatExactSatAtoms,
  parseSatAtoms,
} from "./pages/mine/MineStakePage";
import { computeFcodEstOut } from "./pages/mine/MineFcodStakingPanel";
import {
  buildHitCurveWeights,
  buildTop10RoiWeights,
  morphCurveWeights,
  parseCurveUrlOrCsv,
  simulateStrategyOnRounds,
  summarizeStrategyWeights,
} from "./pages/mine/MineStrategiesPage";
import {
  DEFAULT_MINE_DISPLAY_PREFS,
  sanitizeMineDisplayPrefs,
} from "./pages/mine/mine-preferences";
import {
  computeBbSqueeze,
  computeMacd,
  computeRangeProbabilities,
  computeSupertrend,
} from "./pages/mine/mine-chart-pro-tools";
import {
  computeTradingJournal,
  journalRoundInputs,
} from "./pages/mine/mine-journal-analytics";
import {
  backtestPipeline,
  CURVE_PRESET_BPS,
  DEFAULT_PIPELINES,
  evaluatePipelineLive,
  sanitizePipeline,
} from "./pages/mine/mine-strategy-pipeline";
import {
  scheduleEntryClosed,
  shiftChooseOffsets,
} from "./pages/mine/MineScheduleGrid";

const mineCss = readFileSync(
  new URL("./pages/MineWorkspace.css", import.meta.url),
  "utf8",
);
const wenRetailScopedCss = readFileSync(
  new URL("./vendor/wen-mining/wen-retail-scoped.css", import.meta.url),
  "utf8",
);
const shellCss = readFileSync(new URL("./shell.css", import.meta.url), "utf8");

const mineFiles = [
  "./pages/MineWorkspace.tsx",
  "./pages/mine/MineLeftRail.tsx",
  "./pages/mine/MineMarketChart.tsx",
  "./pages/mine/MineRecordsPanel.tsx",
  "./pages/mine/MineComposer.tsx",
  "./pages/mine/MineAssetsPage.tsx",
  "./pages/mine/MineShareCardModal.tsx",
  "./pages/mine/MinePortfolioPage.tsx",
  "./pages/mine/MineTradingJournal.tsx",
  "./pages/mine/MineStakePage.tsx",
  "./pages/mine/MineStrategiesPage.tsx",
  "./pages/mine/MineStrategyPipeline.tsx",
] as const;

describe("Mine terminal Design Freeze & end-user copy invariants", () => {
  it("preserves desktop 100dvh lock, 2-column independent scroll, and sticky composer chrome", () => {
    expect(mineCss).toMatch(
      /\.mine-shell\.is-mine-terminal\s*\{[^}]*overflow:\s*hidden/s,
    );
    expect(mineCss).toMatch(/\.mine-center-col\s*\{[^}]*overflow-y:\s*auto/s);
    expect(mineCss).toMatch(
      /\.mine-composer-body\s*\{[^}]*overflow-y:\s*auto/s,
    );
    expect(mineCss).toMatch(/\.mine-composer-tabs\s*\{[^}]*flex:\s*none/s);
    expect(mineCss).toMatch(/\.mine-composer-foot\s*\{[^}]*flex:\s*none/s);
    expect(mineCss).toMatch(/\.mine-telemetry-bar\s*\{[^}]*flex:\s*none/s);
  });

  it("keeps visible 7px Chromium scrollbars without unconditional scrollbar-width", () => {
    expect(mineCss).toMatch(/::-webkit-scrollbar\s*\{[^}]*width:\s*7px/s);
    expect(mineCss).toContain("@supports not selector(::-webkit-scrollbar)");

    for (const cssSource of [mineCss, wenRetailScopedCss]) {
      const withoutComments = cssSource.replace(/\/\*[\s\S]*?\*\//g, "");
      const withoutSupports = withoutComments.replace(
        /@supports\s+not\s+selector\(::-webkit-scrollbar\)\s*\{(?:[^{}]|\{[^{}]*\})*\}/g,
        "",
      );
      expect(withoutSupports).not.toMatch(/\bscrollbar-width\s*:/);
      expect(withoutSupports).not.toMatch(/\bscrollbar-color\s*:/);
    }
  });

  it("keeps the hit-rate bar trend label as plain borderless text", () => {
    expect(mineCss).toMatch(
      /\.rmc-hitbar-trend\s*\{[^}]*background:\s*transparent[^}]*padding:\s*0/s,
    );
  });

  it("keeps all end-user Mine UI surfaces free of internal developer jargon", () => {
    const forbidden = [
      /\bLV1X\b/,
      /\bPersonal Self-Keeper\b/i,
      /\bManifest Pin\b/i,
      /\bBPF\b/,
      /\bELF\b/,
      /\bOS Keychain\b/i,
    ];
    for (const rel of mineFiles) {
      const src = readFileSync(new URL(rel, import.meta.url), "utf8");
      const uiLiterals = src
        .split("\n")
        .filter((line) => !line.trimStart().startsWith("import "))
        .filter((line) => !line.trimStart().startsWith("//"))
        .join("\n");
      for (const re of forbidden) {
        expect(uiLiterals, `${rel} matched ${re}`).not.toMatch(re);
      }
    }
  });

  it("uses WENSAT ticker (never bare SAT) and arrow labels for Trend ↑ / Trend ↓", () => {
    const wenMining = readFileSync(
      new URL("./wen-mining.ts", import.meta.url),
      "utf8",
    );
    expect(wenMining).toContain('name: "Trend ↑"');
    expect(wenMining).toContain('name: "Trend ↓"');
    expect(wenMining).not.toMatch(/name:\s*"Trend (?:up|down)"/i);

    for (const rel of mineFiles) {
      const src = readFileSync(new URL(rel, import.meta.url), "utf8");
      expect(src, `${rel} contains bare SAT ticker`).not.toMatch(/\bSAT\b/);
    }
  });

  it("uses WEN smooth Hermite micro-histogram math across Mine chart and Strategies", () => {
    const chartSrc = readFileSync(
      new URL("./pages/mine/MineMarketChart.tsx", import.meta.url),
      "utf8",
    );
    const stratSrc = readFileSync(
      new URL("./pages/mine/MineStrategiesPage.tsx", import.meta.url),
      "utf8",
    );
    expect(chartSrc).toContain("distributionMicrobarHeights");
    expect(chartSrc).toContain("rangeMicrobarColor");
    expect(chartSrc).not.toMatch(/Math\.sin\(/);
    expect(stratSrc).toContain("distributionMicrobarHeights");
    expect(stratSrc).toContain("rangeMicrobarColor");

    const bell = distributionMicrobarHeights([8, 21, 42, 21, 8], 6);
    expect(bell).toHaveLength(5);
    expect(bell[2]).toHaveLength(6);
    // Peak should sit smoothly in the center bucket C and taper monotonically across neighbors
    expect(Math.max(...bell[2])).toBeCloseTo(100, 1);
    expect(bell[1][5]).toBeGreaterThan(bell[1][0]);
    expect(bell[3][0]).toBeGreaterThan(bell[3][5]);
    expect(rangeMicrobarColor(2, 0, 6)).toMatch(/^rgb\(\d+ \d+ \d+\)$/);
    expect(rangeMicrobarColor(2, 0, 6)).not.toBe(rangeMicrobarColor(2, 5, 6));
  });

  it("enforces zero undefined --wt-accent, safe shell.css scrollbars, and 1:1 WEN telemetry + formatting", () => {
    expect(mineCss).not.toContain("--wt-accent");

    const shellWithoutComments = shellCss.replace(/\/\*[\s\S]*?\*\//g, "");
    const shellWithoutSupports = shellWithoutComments.replace(
      /@supports\s+not\s+selector\(::-webkit-scrollbar\)\s*\{(?:[^{}]|\{[^{}]*\})*\}/g,
      "",
    );
    expect(shellWithoutSupports).not.toMatch(/\bscrollbar-width\s*:/);
    expect(shellWithoutSupports).not.toMatch(/\bscrollbar-color\s*:/);

    const railSrc = readFileSync(
      new URL("./pages/mine/MineLeftRail.tsx", import.meta.url),
      "utf8",
    );
    const wsSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    expect(railSrc).not.toContain("94265");
    expect(wsSrc).not.toContain("94265");
    const pool = { roundSlot: 2448, poolSol: 0.12, entries: 10 };
    expect(liveMiningPool({ liveRaceSlot: 2448, livePool: pool })).toEqual(
      pool,
    );
    expect(liveMiningPool({ liveRaceSlot: 2449, livePool: pool })).toBeNull();
    expect(entryCountLabel(pool.entries)).toBe("10 entries");
    expect(entryCountLabel(1)).toBe("1 entry");
    expect(wsSrc).toContain("liveMiningPool(round)");
    expect(wsSrc).toContain("formatSolFloat(livePool.poolSol");
    expect(wsSrc).toContain("entryCountLabel(livePool.entries)");
    expect(wsSrc).not.toContain("WENSAT/r");
    expect(wsSrc).toContain("Unclaimed ");

    // Formatting (mine-format.ts)
    expect(formatSolHuman("100000000")).toBe("0.1");
    expect(formatSatHuman("1250000000000")).toBe("1,250");
    expect(formatSatHuman("1250000000000", { compact: true })).toBe("1.3k");
    expect(formatBtcHuman("1700")).toBe("0.000017");
    expect(parseDecimalToLamports("0.125")).toBe(125_000_000n);

    // Budget & curve math (mine-budget.ts + MineAllocationCurve.tsx)
    const rebal = rebalanceBucketsBps([2000, 2000, 2000, 2000, 2000], 2, 3333);
    expect(rebal.reduce((a, b) => a + b, 0)).toBe(10000);
    expect(rebal[2]).toBe(3333);

    const parsedCurve = parseSharedCurveParam("50,0,0,0,50");
    expect(parsedCurve).toEqual([5000, 0, 0, 0, 5000]);
    expect(parseSharedCurveParam("33.33,33.33,0,0,33.33")).toEqual([
      3334, 3333, 0, 0, 3333,
    ]);

    const lowBudget = computeMiningBudget({
      depositInput: "0.02",
      weightsBps: [2000, 2000, 2000, 2000, 2000],
      roundsCount: 1,
    });
    expect(lowBudget.valid).toBe(false);
    expect(lowBudget.error).toContain("0.01 SOL");

    const multiBudget = computeMiningBudget({
      depositInput: "0.08",
      weightsBps: [2000, 2000, 2000, 2000, 2000],
      roundsCount: 6,
      consecutive: true,
    });
    expect(multiBudget.valid).toBe(true);
    expect(multiBudget.splitFloored).toBe(true);
    expect(multiBudget.consecutiveShortfall).toBe(true);

    expect(computeQuickSolChips([2000, 2000, 2000, 2000, 2000], 1)).toEqual([
      "0.1",
      "0.5",
    ]);
    const fitted = fitAllocationWeightsToBudget(
      [500, 1500, 6000, 1500, 500],
      30_000_000n,
    );
    expect(fitted.reduce((a, b) => a + b, 0)).toBe(10000);
    expect(classifyVolatilityRegime(5, 20).label).toBe("Standard");

    // Multi-entry round aggregation (fixes map.set overwrite bug)
    const agg = aggregatePastRounds(
      [
        {
          roundSlot: 200,
          shardId: 0,
          page: 0,
          entryRow: 0,
          entriesMask: 1,
          selection: 1,
          selectionCode: "B",
          solLamports: "25000000",
          satAtoms: "1000000000",
          vestedSatAtoms: "1000000000",
          btcAtoms: "0",
          solClaimed: false,
          btcClaimed: true,
          stakedSol: 0.025,
        },
        {
          roundSlot: 200,
          shardId: 0,
          page: 0,
          entryRow: 1,
          entriesMask: 1,
          selection: 2,
          selectionCode: "C",
          solLamports: "75000000",
          satAtoms: "3000000000",
          vestedSatAtoms: "3000000000",
          btcAtoms: "5000",
          solClaimed: false,
          btcClaimed: false,
          stakedSol: 0.075,
        },
      ],
      [],
      205,
    );
    expect(agg).toHaveLength(1);
    expect(agg[0].entryCount).toBe(2);
    expect(agg[0].committedLamports).toBe(100_000_000n);
    expect(agg[0].satAwardedAtoms).toBe(4_000_000_000n);
    expect(agg[0].curveWeights).toEqual([0, 2500, 7500, 0, 0]);
  });

  it("enforces 1:1 WEN Assets math, APY formula, 12-column CSV export, and zero fabricated price hacks", () => {
    const assetsSrc = readFileSync(
      new URL("./pages/mine/MineAssetsPage.tsx", import.meta.url),
      "utf8",
    );
    expect(assetsSrc).not.toContain("* 150");
    expect(assetsSrc).toContain("Actual hits vs. crowd stake");
    expect(assetsSrc).toContain("Yield Flow");
    expect(assetsSrc).toContain("Assets status bar");

    // Live BTC APY calculation (returns null whenever any market price/rate is absent)
    expect(
      computeLiveBtcApyPct({
        dailyPoolBtc: 0.01,
        activeWensat: 1_000_000,
        btcUsd: 90_000,
        wensatUsd: 0.1,
      }),
    ).toBeCloseTo(328.5, 1);
    expect(
      computeLiveBtcApyPct({
        dailyPoolBtc: 0.01,
        activeWensat: 1_000_000,
        btcUsd: 90_000,
        wensatUsd: null,
      }),
    ).toBeNull();
    expect(formatApyPct(null)).toBe("—");
    expect(formatApyPct(4.256)).toBe("4.26%");
    expect(formatApyPct(28.44)).toBe("28.4%");
    expect(formatApyPct(142.8)).toBe("143%");

    // Largest-remainder normalization sums cleanly to 10,000 bps
    const norm = normalizeLargestRemainderBps([1, 1, 1, 0, 0]);
    expect(norm.reduce((a, b) => a + b, 0)).toBe(10000);
    expect(norm).toEqual([3400, 3300, 3300, 0, 0]);
    expect(normalizeLargestRemainderBps([0, 0, 0, 0, 0])).toEqual([
      2000, 2000, 2000, 2000, 2000,
    ]);

    // Observed miner curve weights by committed SOL across settled rounds
    const observed = computeObservedMinerCurveBps("WalletA", [
      {
        roundSlot: 10,
        phase: "settled",
        settledAt: 1700000600,
        winningRange: 2,
        code: "C",
        moveBps: 4,
        poolSol: 6,
        minerCount: 2,
        minerSat: 28.5,
        crowdShares: [0, 0.25, 0.75, 0, 0],
        miners: [
          {
            address: "WalletA",
            shortAddress: "Wall…letA",
            entries: 1,
            exactHits: 1,
            committedSol: 3,
            returnedSol: 3,
            netSol: 0,
            roiBps: 0,
            earnedSat: 20,
            earnedBtc: 0.001,
            favoriteRange: 2,
          },
        ],
      },
      {
        roundSlot: 11,
        phase: "settled",
        settledAt: 1700001200,
        winningRange: 1,
        code: "B",
        moveBps: -12,
        poolSol: 5,
        minerCount: 1,
        minerSat: 28.5,
        crowdShares: [0, 1, 0, 0, 0],
        miners: [
          {
            address: "WalletA",
            shortAddress: "Wall…letA",
            entries: 1,
            exactHits: 1,
            committedSol: 1,
            returnedSol: 1,
            netSol: 0,
            roiBps: 0,
            earnedSat: 28.5,
            earnedBtc: 0.002,
            favoriteRange: 1,
          },
        ],
      },
    ]);
    expect(observed).toEqual([0, 2500, 7500, 0, 0]);

    // Signed SOL formatting uses true Unicode minus
    expect(formatSignedSol(-0.25)).toBe("−0.25 SOL");
    expect(formatSignedSol(1.5)).toBe("+1.5 SOL");
    expect(formatSignedSol(0)).toBe("0 SOL");

    // 12-column canonical WEN CSV export
    const csv = buildRoundsCsv([
      {
        roundSlot: 209,
        phase: "settled",
        start: 1700000000,
        settledAt: 1700000600,
        winningRange: 2,
        code: "C",
        moveBps: 3,
        innerBps: 5,
        outerBps: 20,
        poolSol: 5.5,
        minerCount: 4,
        exactWinRateBps: 4250,
        forfeituresSol: 0.32,
        minerSat: 28.5,
        minerBtcTotal: 0.0012,
        crowdShares: [0.1, 0.2, 0.4, 0.2, 0.1],
      },
    ]);
    const [hdr, row] = csv.split("\n");
    expect(hdr.split(",")).toHaveLength(12);
    expect(hdr).toBe(
      "round,start_utc,winning_range,move_bps,inner_bps,outer_bps,pool_sol,miners,win_rate_pct,reward_pool_sol,wensat_issued,btc_won",
    );
    expect(row).toContain(
      "209,2023-11-14T22:13:20.000Z,C,3,5,20,5.500000,4,42.50,0.320000,28.5000,0.00120000",
    );
  });

  it("enforces 1:1 WEN Portfolio math, live-only claims, zero fake 0.05 SOL fallback, and 11-column CSV export", () => {
    const portfolioSrc = readFileSync(
      new URL("./pages/mine/MinePortfolioPage.tsx", import.meta.url),
      "utf8",
    );
    expect(portfolioSrc).not.toContain("Math.max(solRet, 0.05)");
    expect(portfolioSrc).toContain("hideTitle={true}");
    expect(portfolioSrc).toContain("Portfolio status bar");
    expect(portfolioSrc).toContain("Lifetime claimed");
    expect(portfolioSrc).toContain("Portfolio Scope");

    const protoBySlot = new Map([
      [
        215,
        {
          roundSlot: 215,
          start: 1700000000,
          settledAt: 1700000600,
          phase: "settled",
          winningRange: 2,
          code: "C",
          moveBps: 2,
          poolSol: 4.5,
          minerCount: 3,
          minerSat: 28.5,
          crowdShares: [0.1, 0.2, 0.4, 0.2, 0.1],
        },
      ],
    ]);

    const settled = [
      {
        roundSlot: 215,
        shardId: 255,
        page: 0,
        entryRow: 0,
        entriesMask: 1,
        selection: 2,
        selectionCode: "C",
        solLamports: "99500000",
        satAtoms: "0",
        vestedSatAtoms: "0",
        satAwardedAtoms: "5000000000",
        satClaimedAtoms: "5000000000",
        btcAtoms: "0",
        btcAwardedAtoms: "1500",
        solClaimed: true,
        btcClaimed: true,
        stakedSol: 0.1,
        exact: true,
        winningRange: 2,
      },
      {
        roundSlot: 216,
        shardId: 255,
        page: 0,
        entryRow: 1,
        entriesMask: 2,
        selection: 0,
        selectionCode: "A",
        solLamports: "90000000",
        satAtoms: "0",
        vestedSatAtoms: "0",
        satAwardedAtoms: "0",
        satClaimedAtoms: "0",
        btcAtoms: "0",
        btcAwardedAtoms: "0",
        solClaimed: false,
        btcClaimed: false,
        stakedSol: 0.1,
        exact: false,
        winningRange: 3,
      },
    ];
    // A recorded return survives page closure. An old false flag cannot authorize a new payment.
    const archived = summarizePortfolioRounds(
      settled,
      [],
      [],
      protoBySlot,
      218,
    );
    expect(archived[0]).toMatchObject({
      roundSlot: 216,
      hasUnclaimed: false,
      solReturnLamports: 90_000_000n,
      solClaimedLamports: 0n,
      solUnclaimedLamports: 0n,
    });
    expect(buildPortfolioCsv(archived, protoBySlot).split("\n")[1]).toMatch(
      /,no,$/,
    );
    const live = [settled[1], settled[1]];
    const rounds = summarizePortfolioRounds(
      settled,
      live,
      [],
      protoBySlot,
      218,
    );
    expect(aggregatePastRounds(live, [], 218, [], settled)[0]).toMatchObject({
      roundSlot: 216,
      entryCount: 1,
      hasUnclaimed: true,
      solUnclaimedLamports: 90_000_000n,
    });
    expect(rounds[0].solUnclaimedLamports).toBe(90_000_000n);
    expect(rounds[0].entryCount).toBe(1);

    expect(rounds).toHaveLength(2);
    expect(rounds[0].roundSlot).toBe(216);
    expect(rounds[0].hasUnclaimed).toBe(true);
    expect(rounds[1].roundSlot).toBe(215);
    expect(rounds[1].hasUnclaimed).toBe(false);
    expect(rounds[1].solClaimedLamports).toBe(99_500_000n);
    expect(rounds[1].satClaimedAtoms).toBe(5_000_000_000n);
    expect(rounds[1].btcClaimedAtoms).toBe(1500n);
    expect(rounds[1].exactStakeLamports).toBe(100_000_000n);

    // Performance computation: exact 50% stake-weighted hit rate, negative net SOL -> Cost/WENSAT
    const perf = computePortfolioPerformance(
      rounds,
      {
        cluster: "devnet",
        window: "all",
        volumeSol: 20,
        roundsCount: 10,
        minersCount: 2,
        satAwarded: 285,
        avgWinRateBps: 2500,
        miners: [],
        winners: [
          {
            address: "WalletMine11111111111111111111111111111111",
            shortAddress: "Wall…1111",
            status: "winner",
            rounds: 2,
            wins: 1,
            hitRateBps: 5000,
            bestStreak: 3,
            committedSol: 0.2,
            returnedSol: 0.1895,
            netSol: -0.0105,
            earnedSat: 5,
            earnedBtc: 0.000015,
            lastRoundSlot: 216,
          },
        ],
        rounds: [],
        source: "test",
        observedAt: 1700000600,
      },
      "WalletMine11111111111111111111111111111111",
      500n,
    );
    expect(perf.rank).toBe(1);
    expect(perf.hitNum).toBeCloseTo(50.0, 1);
    expect(perf.hitDelta).toBeCloseTo(25.0, 1);
    expect(perf.bestStreak).toBe(3);
    expect(perf.totalBtcEarned).toBe(2000n);
    expect(perf.costSolPerSat).toBeCloseTo(0.0105 / 5, 5);
    expect(perf.rangeAvgPcts).toEqual([50, 0, 50, 0, 0]);

    // 11-column WEN Portfolio CSV export (including Stage 3 Journal round note column)
    const csv = buildPortfolioCsv(rounds, protoBySlot, {
      "215": "Tight center, Asia",
    });
    const lines = csv.split("\n");
    expect(lines).toHaveLength(3);
    expect(lines[0]).toBe(
      "asset,round,start_utc,entries,committed_sol,returned_sol,net_sol,wensat_awarded,btc_acquired,unclaimed,note",
    );
    expect(lines[0].split(",")).toHaveLength(11);
    expect(lines[1]).toMatch(/,yes,$/);
    expect(lines[2]).toContain(
      'Satcoin,215,2023-11-14T22:13:20.000Z,1,0.100000,0.099500,-0.000500,5.000000,0.00001500,no,"Tight center, Asia"',
    );
  });

  it("enforces 1:1 WEN Stake math, dust-protected unstake, real inflows filtering, and zero fabricated APY hacks", () => {
    const stakeSrc = readFileSync(
      new URL("./pages/mine/MineStakePage.tsx", import.meta.url),
      "utf8",
    );
    expect(stakeSrc).not.toContain("94250");
    expect(stakeSrc).not.toContain("* 0.013");
    expect(stakeSrc).toContain("Staking status bar");
    expect(stakeSrc).toContain("BTC Rewards");
    expect(stakeSrc).toContain("wrx-stake-asset-switch");
    expect(stakeSrc).toContain("MineFcodStakingPanel");
    expect(stakeSrc).toContain("projectWensatStreamAt");
    expect(stakeSrc).toContain("wrx-stake-bridge");
    expect(stakeSrc).not.toContain("BTC Yield Simulator");

    // Live WENSAT BTC stream projection advances remaining + user claimable pro-rata
    const projected = projectWensatStreamAt(
      {
        observedAt: 1000,
        phase: 1,
        totalActiveSat: 100,
        userActiveSat: 25,
        streamRemainingBtc: 1,
        streamEndTs: 1100,
        claimableBtc: 0.5,
      },
      1050,
    );
    expect(projected.streamRemainingBtc).toBe("50000000");
    expect(projected.claimableBtcAtoms).toBe("62500000");

    // Exact BigInt WENSAT parser / formatter
    expect(parseSatAtoms("12.5")).toBe(12_500_000_000n);
    expect(parseSatAtoms("0.000000001")).toBe(1n);
    expect(parseSatAtoms("-5")).toBeNull();
    expect(formatExactSatAtoms(12_500_000_000n)).toBe("12.5");
    expect(formatExactSatAtoms(100_000_000_000n)).toBe("100");

    // Percentage chips enforce min 1 WENSAT on stake & dust protection on unstake
    expect(applyStakePercent(2_000_000_000n, 25, "stake")).toBe(1_000_000_000n);
    expect(applyStakePercent(1_500_000_000n, 50, "unstake")).toBe(500_000_000n);
    expect(applyStakePercent(1_000_000_000n, 50, "unstake")).toBe(
      1_000_000_000n,
    );

    // Unstake deducts pending_stake before active_stake and rejects dust remainder
    const dustProj = computeStakeProjection({
      mode: "unstake",
      parsedAtoms: 9_500_000_000n,
      activeBig: 8_000_000_000n,
      pendingBig: 2_000_000_000n,
      poolActiveBig: 100_000_000_000n,
      canActivate: false,
      walletSatBig: 50_000_000_000n,
      hasStakingState: true,
      paused: false,
      phase: 1,
    });
    expect(dustProj.validUnstakeAmount).toBe(false);

    const pendingFirstProj = computeStakeProjection({
      mode: "unstake",
      parsedAtoms: 2_000_000_000n,
      activeBig: 8_000_000_000n,
      pendingBig: 2_000_000_000n,
      poolActiveBig: 100_000_000_000n,
      canActivate: false,
      walletSatBig: 50_000_000_000n,
      hasStakingState: true,
      paused: false,
      phase: 1,
    });
    expect(pendingFirstProj.validUnstakeAmount).toBe(true);
    // Deducting 2 from pending leaves active=8 unchanged -> 8.00% share
    expect(pendingFirstProj.projectedSharePct).toBe("8.00");

    // Staking inflows filter strictly on real stakingSolSol > 0 and return null APY when wensatUsd missing
    const yieldRes = computeStakingYieldSummary({
      rounds: [
        {
          roundSlot: 57,
          start: 1700000000,
          settledAt: 1700000600,
          phase: "bootstrap",
          code: "C",
          moveBps: 2,
          poolSol: 5,
          minerCount: 3,
          minerSat: 28.5,
          stakingSolSol: 0,
          crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
        },
        {
          roundSlot: 56,
          start: 1699999400,
          settledAt: 1700000000,
          phase: "normal",
          code: "D",
          moveBps: 8,
          poolSol: 1.5,
          minerCount: 2,
          minerSat: 28.5,
          minerBtcTotal: 0.0001,
          minerBtcSolSol: 0.05,
          stakingSolSol: 0.01,
          crowdShares: [0.1, 0.2, 0.3, 0.3, 0.1],
        },
      ],
      streamRemainingBtcAtoms: 0n,
      streamEndTs: 0,
      nowSec: 1700001000,
      poolActiveBig: 100_000_000_000n,
      activeBig: 100_000_000_000n,
      addedActiveBig: 0n,
      btcUsd: 90000,
      wensatUsd: null,
    });
    expect(yieldRes.recentStakerRounds).toHaveLength(1);
    expect(yieldRes.recentStakerRounds[0].roundSlot).toBe(56);
    expect(yieldRes.trailing24hStakingBtc).toBeCloseTo(0.00002, 7);
    expect(yieldRes.liveBtcApyPct).toBeNull();

    // Est. 24h must reflect actual active stake (null when user activeBig===0n regardless of typed amount)
    const zeroActiveYield = computeStakingYieldSummary({
      rounds: [],
      streamRemainingBtcAtoms: 100_000n,
      streamEndTs: 1700001000 + 86400,
      nowSec: 1700001000,
      poolActiveBig: 100_000_000_000n,
      activeBig: 0n,
      addedActiveBig: 50_000_000_000n,
      btcUsd: 90000,
      wensatUsd: null,
    });
    expect(zeroActiveYield.estUser24hBtc).toBeNull();

    // When streamRemSec < 60 and no trailing inflows exist, dailyPoolBtc must stay null (not unscaled remBtc)
    const subMinuteYield = computeStakingYieldSummary({
      rounds: [],
      streamRemainingBtcAtoms: 50_000n,
      streamEndTs: 1700001030,
      nowSec: 1700001000,
      poolActiveBig: 100_000_000_000n,
      activeBig: 20_000_000_000n,
      btcUsd: 90000,
      wensatUsd: null,
    });
    expect(subMinuteYield.dailyPoolBtc).toBeNull();
    expect(subMinuteYield.estUser24hBtc).toBeNull();

    // Warmup fallback must never hardcode 50% and maturity auto-refresh is wired
    expect(stakeSrc).not.toContain(": 50;");
    expect(stakeSrc).toContain("onRefreshStaking");
    expect(stakeSrc).toContain("readStakeAssetFromHash");
  });

  it("enforces 1:1 WEN Strategies exact near-miss math, Hit Curve pruning, URL/CSV parsing, and layout invariants", () => {
    const stratSrc = readFileSync(
      new URL("./pages/mine/MineStrategiesPage.tsx", import.meta.url),
      "utf8",
    );
    expect(stratSrc).toContain("Strategies status bar");
    expect(stratSrc).toContain("Avg credit");
    expect(stratSrc).toContain('className="mine-dialog"');
    expect(stratSrc).toContain("Interactive Strategy Builder");
    expect(stratSrc).not.toContain("0.97");

    // Wide [20/20/20/20/20] on a settled round with winningRange=2 (C), innerBps=5, outerBps=20, moveBps=0:
    // Exact stake-weighted hit rate MUST be 20.0% (NOT 100%).
    // C spans [-5, +5] (width=10); moveBps=0 is dist 5 from both B and D -> prox = 1 - 5/10 = 0.5 -> nearRet = 0.925
    // Expected retained = 0.2 * (0.90 + 0.925 + 0.995 + 0.925 + 0.90) = 0.929 -> 92.90%
    const singleRound = {
      roundSlot: 300,
      start: 1700000000,
      settledAt: 1700000600,
      phase: "normal",
      winningRange: 2,
      code: "C",
      moveBps: 0,
      innerBps: 5,
      outerBps: 20,
      poolSol: 5,
      minerCount: 4,
      minerSat: 28.5,
      minerBtcTotal: 0.001,
      totalCreditWeight: "1000000000", // 1.0 SOL effective credit weight
      crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
    };
    const singleSim = simulateStrategyOnRounds(
      [2000, 2000, 2000, 2000, 2000],
      0.2,
      [singleRound],
    );
    expect(singleSim.rounds).toBe(1);
    expect(singleSim.exactHitPct).toBeCloseTo(20.0, 2);
    expect(singleSim.retainedPct).toBeCloseTo(92.9, 2);

    const sim = simulateStrategyOnRounds([2000, 2000, 2000, 2000, 2000], 0.2, [
      singleRound,
      {
        roundSlot: 301,
        start: 1700000600,
        settledAt: 1700001200,
        phase: "void",
        code: "VOID",
        moveBps: 0,
        innerBps: 5,
        outerBps: 20,
        poolSol: 2,
        minerCount: 2,
        minerSat: 0,
        minerBtcTotal: 0,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      },
    ]);
    expect(sim.rounds).toBe(2);
    // WEN excludes void refunds (Round 301) from committed/returned totals so voids neither deflate Hit % nor dilute Retained %:
    expect(sim.exactHitPct).toBeCloseTo(20.0, 2);
    expect(sim.retainedPct).toBeCloseTo(92.9, 2);
    expect(sim.outcomes).toHaveLength(2);
    // Outcomes always return newest-first regardless of input sort order:
    expect(sim.outcomes[0].kind).toBe("void");
    expect(BigInt(sim.estSatAtoms)).toBeGreaterThan(0n);
    expect(BigInt(sim.estBtcAtoms)).toBeGreaterThan(0n);

    // Hit Curve drops <5% tail bins and sums strictly to 10,000 bps
    const hitCurve = buildHitCurveWeights([
      ...Array.from({ length: 19 }, (_, idx) => ({
        roundSlot: 400 + idx,
        settledAt: 1700000600 + idx * 600,
        phase: "normal",
        winningRange: 2,
        code: "C",
        moveBps: 1,
        poolSol: 5,
        minerCount: 3,
        minerSat: 28.5,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      })),
      {
        roundSlot: 419,
        settledAt: 1700012000,
        phase: "normal",
        winningRange: 0,
        code: "A",
        moveBps: -40,
        poolSol: 5,
        minerCount: 3,
        minerSat: 28.5,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      },
    ]);
    expect(hitCurve).not.toBeNull();
    expect(hitCurve!.reduce((a, b) => a + b, 0)).toBe(10000);
    // 1/20 = 5% is kept; test 1/25 = 4% is pruned to 0
    const prunedCurve = buildHitCurveWeights([
      ...Array.from({ length: 24 }, (_, idx) => ({
        roundSlot: 500 + idx,
        settledAt: 1700000600 + idx * 600,
        phase: "normal",
        winningRange: 2,
        code: "C",
        moveBps: 1,
        poolSol: 5,
        minerCount: 3,
        minerSat: 28.5,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      })),
      {
        roundSlot: 524,
        settledAt: 1700015000,
        phase: "normal",
        winningRange: 0,
        code: "A",
        moveBps: -40,
        poolSol: 5,
        minerCount: 3,
        minerSat: 28.5,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      },
    ]);
    expect(prunedCurve).toEqual([0, 0, 10000, 0, 0]);

    // URL and CSV curve parsing
    expect(
      parseCurveUrlOrCsv("https://wen.network/#/mine?curve=10,20,40,20,10"),
    ).toEqual([1000, 2000, 4000, 2000, 1000]);
    expect(parseCurveUrlOrCsv("10, 20, 40, 20, 10")).toEqual([
      1000, 2000, 4000, 2000, 1000,
    ]);
    expect(parseCurveUrlOrCsv("invalid")).toBeNull();

    // Curve morph & Top 10 ROI normalization sum strictly to 10,000 bps
    const morphed = morphCurveWeights([2000, 2000, 2000, 2000, 2000], "center");
    expect(morphed.reduce((a, b) => a + b, 0)).toBe(10000);
    expect(morphed[2]).toBeGreaterThan(2000);
    expect(morphCurveWeights([0, 0, 10000, 0, 0], "flat")).toEqual([
      2000, 2000, 2000, 2000, 2000,
    ]);
    const top10Curve = buildTop10RoiWeights({
      cluster: "devnet",
      window: "all",
      volumeSol: 10,
      roundsCount: 2,
      minersCount: 1,
      satAwarded: 20,
      miners: [],
      source: "test",
      observedAt: 1700000000,
      winners: [
        {
          address: "Winner1111111111111111111111111111111111111",
          shortAddress: "Winn…1111",
          status: "active",
          rounds: 2,
          wins: 2,
          committedSol: 5,
          returnedSol: 5.2,
          netSol: 0.2,
          earnedSat: 10,
          earnedBtc: 0.001,
          lastRoundSlot: 1,
          favoriteRange: 2,
          rangeStakeSol: [0, 1, 8, 1, 0],
        },
      ],
      rounds: [],
    });
    expect(top10Curve).not.toBeNull();
    expect(top10Curve!.reduce((a, b) => a + b, 0)).toBe(10000);

    // Zero-lookahead UTC window filtering + conditional curve switching
    const utcMorningTs = Date.UTC(2026, 0, 1, 2, 0, 0) / 1000; // 02:00 UTC (Asia)
    const utcAfternoonTs = Date.UTC(2026, 0, 1, 15, 0, 0) / 1000; // 15:00 UTC (NY)
    const ruleSim = simulateStrategyOnRounds(
      [2000, 2000, 2000, 2000, 2000],
      0.2,
      [
        {
          ...singleRound,
          roundSlot: 600,
          start: utcMorningTs,
          settledAt: utcMorningTs + 600,
        },
        {
          ...singleRound,
          roundSlot: 601,
          start: utcAfternoonTs,
          settledAt: utcAfternoonTs + 600,
          moveBps: 5,
        },
      ],
      {
        utcWindows: [{ startMinute: 780, endMinute: 1260 }],
        rules: [
          {
            when: [
              {
                metric: "realizedVolBps",
                lookbackMinutes: 60,
                operator: "lte",
                valueBps: 10,
              },
            ],
            weightsBps: [0, 0, 10000, 0, 0],
          },
        ],
      },
    );
    expect(ruleSim.skippedRounds).toBe(1);
    expect(ruleSim.rounds).toBe(1);
    // Prior round (02:00 UTC) had 0 moveBps -> rule fires on afternoon round -> 100% C -> 99.5% returned
    expect(ruleSim.retainedPct).toBeCloseTo(99.5, 2);
    expect(summarizeStrategyWeights([1000, 2000, 4000, 2000, 1000])).toContain(
      "C 40%",
    );
  });

  it("keeps Mine chart header free of Kraken venue clutter and pins global sticky top/bottom bar with red update alert", () => {
    const chartSrc = readFileSync(
      new URL("./pages/mine/MineMarketChart.tsx", import.meta.url),
      "utf8",
    );
    expect(chartSrc).not.toContain('"Kraken"');
    expect(chartSrc).not.toContain("feedVenueLabel");

    expect(shellCss).toMatch(
      /\.wt\s+\.shell-footer\s*\{[^}]*height:\s*30px[^}]*position:\s*sticky[^}]*bottom:\s*0/s,
    );
    expect(shellCss).toMatch(
      /\.wt\s+button\.shell-update-alert\s*\{[^}]*color:\s*var\(--shell-accent-text\)/s,
    );
  });

  it("verifies Stage 0-4 display preferences, chart pro indicators, journal analytics, and zero-lookahead pipeline engine", () => {
    // Stage 0/1 Display preferences sanitization (Sharp default, 2-col Option A layout migration, strict bounds)
    expect(DEFAULT_MINE_DISPLAY_PREFS.cornerStyle).toBe("sharp");
    expect(DEFAULT_MINE_DISPLAY_PREFS.layoutPreset).toBe("default");
    const cleanPrefs = sanitizeMineDisplayPrefs({
      fontScale: "bogus",
      cornerStyle: "soft",
      layoutPreset: "trader",
      chartHeightPx: 380,
      soundMode: "important",
      showPreviewBands: false,
      highContrast: true,
    });
    expect(cleanPrefs.fontScale).toBe("default");
    expect(cleanPrefs.cornerStyle).toBe("soft");
    expect(cleanPrefs.layoutPreset).toBe("flipped");
    expect(
      sanitizeMineDisplayPrefs({ layoutPreset: "focus" }).layoutPreset,
    ).toBe("default");
    expect(sanitizeMineDisplayPrefs({ layoutPreset: "pro" }).layoutPreset).toBe(
      "pro",
    );
    expect(cleanPrefs.chartHeightPx).toBe(380);
    expect(
      sanitizeMineDisplayPrefs({ chartHeightPx: 999 }).chartHeightPx,
    ).toBeNull();

    // Stage 2 Chart Pro indicators (MACD, SuperTrend, BB Squeeze, Live Range Probabilities)
    const synthBars = Array.from({ length: 48 }, (_, i) => {
      const base = 90_000 + i * 28 + (i % 4 === 0 ? -12 : 14);
      return {
        time: 1_730_000_000 + i * 600,
        open: base - 10,
        high: base + 35,
        low: base - 30,
        close: base + 12,
      };
    });
    const macd = computeMacd(synthBars);
    expect(macd.macd.length).toBeGreaterThan(10);
    expect(macd.histogram.length).toBeGreaterThan(5);
    const st = computeSupertrend(synthBars);
    expect(st.length).toBeGreaterThan(15);
    expect(st[st.length - 1].direction).toBe(1);
    const sqz = computeBbSqueeze(synthBars);
    expect(sqz.ready).toBe(true);
    expect(sqz.widthBps).toBeGreaterThan(0);

    const probs = computeRangeProbabilities({
      openPrice: 90_000,
      currentPrice: 90_000,
      innerBps: 5,
      outerBps: 20,
      remainingSec: 300,
      bars: synthBars,
    });
    expect(probs).not.toBeNull();
    expect(probs!.reduce((a, b) => a + b, 0)).toBe(100);
    expect(probs![2]).toBeGreaterThan(0);

    // Stage 3 Trading Journal analytics
    const journal = computeTradingJournal({
      rounds: [
        {
          roundSlot: 1001,
          committedSol: 0.1,
          returnedSol: 0.0995,
          exactStakeSol: 0.1,
          satAwarded: 5,
          btcAwarded: 0.000012,
          curveWeightsBps: [0, 0, 10000, 0, 0],
          winningRange: 2,
          startSec: 1_730_000_000,
          innerBps: 5,
          outerBps: 20,
        },
        {
          roundSlot: 1002,
          committedSol: 0.1,
          returnedSol: 0.09,
          exactStakeSol: 0,
          satAwarded: 0,
          btcAwarded: 0,
          curveWeightsBps: [0, 0, 0, 0, 10000],
          winningRange: 1,
          startSec: 1_730_000_600,
          innerBps: 8,
          outerBps: 30,
        },
      ],
      sessions: [],
    });
    expect(journal.roundsCount).toBe(2);
    expect(journal.hitRatePct).toBeCloseTo(50, 1);
    expect(journal.rangeMatrix).toHaveLength(5);
    expect(journal.byPreset.length).toBeGreaterThan(0);
    expect(journal.byRegime.length).toBeGreaterThan(0);

    // Stage 4 Visual Strategy Pipeline live evaluator + zero-lookahead backtester
    expect(DEFAULT_PIPELINES).toHaveLength(3);
    const pipe = sanitizePipeline(DEFAULT_PIPELINES[0]);
    const liveEval = evaluatePipelineLive(pipe, synthBars);
    expect(liveEval.readings.ready).toBe(true);
    expect(liveEval.recommendedWeights.reduce((a, b) => a + b, 0)).toBe(10000);

    const btRounds = synthBars.slice(24).map((b, idx) => ({
      roundSlot: 2000 + idx,
      start: b.time,
      openPriceUsd: b.open,
      closePriceUsd: b.close,
      winningRange: 3,
      innerBps: 5,
      outerBps: 20,
      minerSat: 28.5,
    }));
    const bt = backtestPipeline({
      pipeline: pipe,
      rounds: btRounds,
      tenMinBars: synthBars,
    });
    expect(bt.roundsTested).toBeGreaterThan(0);
    expect(bt.equityPoints.length).toBe(bt.roundsTested);
    expect(bt.baselineWideRetainedPct).toBeGreaterThan(80);
  });

  it("preserves Sprint 2B Wave 2 Pro-Desk parity upgrades, explicit SVG sizing, and WEN §6B bug guards", () => {
    const css = readFileSync(
      new URL("./pages/MineWorkspace.css", import.meta.url),
      "utf8",
    );
    const assetsSrc = readFileSync(
      new URL("./pages/mine/MineAssetsPage.tsx", import.meta.url),
      "utf8",
    );
    const portfolioSrc = readFileSync(
      new URL("./pages/mine/MinePortfolioPage.tsx", import.meta.url),
      "utf8",
    );
    const journalSrc = readFileSync(
      new URL("./pages/mine/MineTradingJournal.tsx", import.meta.url),
      "utf8",
    );
    const fcodSrc = readFileSync(
      new URL("./pages/mine/MineFcodStakingPanel.tsx", import.meta.url),
      "utf8",
    );
    const stratSrc = readFileSync(
      new URL("./pages/mine/MineStrategiesPage.tsx", import.meta.url),
      "utf8",
    );
    const pipeSrc = readFileSync(
      new URL("./pages/mine/MineStrategyPipeline.tsx", import.meta.url),
      "utf8",
    );

    // Explicit !important dimensions on every custom Wave 2 data-viz SVG (anti-20px collapse guard)
    expect(css).toContain("width: 124px !important;");
    expect(css).toContain("width: 120px !important;");
    expect(css).toContain("height: 66px !important;");
    expect(css).toContain("width: 38px !important;");
    expect(css).toContain("width: 64px !important;");
    expect(css).toContain("width: 44px !important;");
    expect(css).toContain("width: 34px !important;");
    expect(css).toContain("height: 40px !important;");
    expect(css).toContain("width: 188px !important;");

    // Assets Wave 2 + honest guards + M5.6a WEN parity
    expect(assetsSrc).not.toContain("SupplyDecayMiniChart");
    expect(assetsSrc).not.toContain("Issuance · −5%/yr");
    expect(assetsSrc).not.toContain("Math.pow(0.86, yr)");
    expect(assetsSrc).toContain("Crowd vs. Top");
    expect(assetsSrc).toContain("wrx-crowd-roi-row");
    expect(assetsSrc).not.toContain("<h3>Crowd Sentiment</h3>");
    expect(assetsSrc).toContain("24h UTC Volatility Heatmap");
    expect(assetsSrc).toContain("const rowOrder = [4, 3, 2, 1, 0]");
    expect(assetsSrc).toContain("wrx-hm2-sweep");
    expect(assetsSrc).toContain("00h ASIA");
    expect(assetsSrc).toContain("08h LONDON");
    expect(assetsSrc).toContain("16h NEW YORK · 24h UTC");
    expect(assetsSrc).not.toContain("Click to filter");
    expect(assetsSrc).toContain("VolatilityArcGauge");
    expect(assetsSrc).toContain("YieldFlowDonut");
    expect(assetsSrc).toContain("Mine edge →");
    expect(assetsSrc).toContain("Show Strategies Used");
    expect(assetsSrc).toContain("Yield Flow");
    expect(assetsSrc).toContain("Miner vs. You");
    expect(assetsSrc.indexOf("<h4>Observed A–E curve</h4>")).toBeLessThan(
      assetsSrc.indexOf("<h4>Miner vs. You</h4>"),
    );

    // Portfolio & Insights Wave 2 + M5.6a WEN parity + P0 crash/void-refund guards
    expect(portfolioSrc).toContain('useState<PortfolioMidTab>("journal")');
    expect(portfolioSrc).toContain("wrx-pf-hold-ring");
    expect(portfolioSrc).toContain("SOL retained");
    expect(portfolioSrc).toContain("Insights");
    expect(journalSrc).toContain("Sync archive");
    expect(journalSrc).not.toContain("QUICK_SETUP_TAGS");
    expect(journalSrc.indexOf("const hourlyBlocks = useMemo")).toBeLessThan(
      journalSrc.indexOf("if (rounds.length === 0)"),
    );

    const voidedPerf = computePortfolioPerformance(
      [
        {
          roundSlot: 950,
          entryCount: 1,
          committedLamports: 100_000_000n,
          exactStakeLamports: 0n,
          solReturnLamports: 100_000_000n,
          solUnclaimedLamports: 0n,
          solClaimedLamports: 100_000_000n,
          satAwardedAtoms: 0n,
          satVestedAtoms: 0n,
          satClaimedAtoms: 0n,
          satUnclaimedAtoms: 0n,
          btcAcquiredAtoms: 0n,
          btcUnclaimedAtoms: 0n,
          btcClaimedAtoms: 0n,
          btcEscapeLamports: 0n,
          hasUnclaimed: false,
          winningRange: null,
          curveWeights: [2000, 2000, 2000, 2000, 2000],
          entries: [],
        },
        {
          roundSlot: 951,
          entryCount: 1,
          committedLamports: 100_000_000n,
          exactStakeLamports: 100_000_000n,
          solReturnLamports: 99_500_000n,
          solUnclaimedLamports: 0n,
          solClaimedLamports: 99_500_000n,
          satAwardedAtoms: 5_000_000_000n,
          satVestedAtoms: 5_000_000_000n,
          satClaimedAtoms: 5_000_000_000n,
          satUnclaimedAtoms: 0n,
          btcAcquiredAtoms: 0n,
          btcUnclaimedAtoms: 0n,
          btcClaimedAtoms: 0n,
          btcEscapeLamports: 0n,
          hasUnclaimed: false,
          winningRange: 2,
          curveWeights: [0, 0, 10000, 0, 0],
          entries: [],
        },
      ],
      null,
      undefined,
      0n,
    );
    expect(voidedPerf.winRounds).toBe(1);
    expect(voidedPerf.bestStreak).toBe(1);

    const voidedJournal = computeTradingJournal({
      rounds: [
        {
          roundSlot: 950,
          startSec: 1_730_000_000,
          committedSol: 0.1,
          returnedSol: 0.1,
          exactStakeSol: 0,
          satAwarded: 0,
          btcAwarded: 0,
          winningRange: null,
        },
      ],
    });
    expect(voidedJournal.hitRatePct).toBe(0);
    expect(voidedJournal.bestWinStreak).toBe(0);

    // FCOD Staking Wave 3 + honest guards (ERC-4626 virtual offsets, ceiling exit fee, live stream projection)
    expect(fcodSrc).toContain("Liquid xFCOD Vault");
    expect(fcodSrc).toContain("virtualUnits");
    expect(fcodSrc).toContain("totalShares");
    expect(fcodSrc).not.toContain("0 or ≥ 1 xFCOD left");
    expect(fcodSrc).toContain("realWalletSharePct");
    expect(fcodSrc).toContain("liveStreamRemainingFcod");
    expect(fcodSrc).toContain("+ 9999n");

    const tinyRedeem = computeFcodEstOut({
      configured: true,
      mode: "unstake",
      amountInput: "0.000000001",
      decimals: 9,
      totalShares: 100,
      effectiveAssetsFcod: 100,
      exitFeeBps: 25,
    });
    expect(tinyRedeem?.feeAtoms).toBe(1n);
    const fullRedeem = computeFcodEstOut({
      configured: true,
      mode: "unstake",
      amountInput: "100",
      decimals: 9,
      totalShares: 100,
      effectiveAssetsFcod: 120,
      exitFeeBps: 25,
    });
    expect(fullRedeem?.feeAtoms).toBe(0n);
    expect(fullRedeem?.out).toBeCloseTo(120, 6);

    // Strategies Visual Studio (M5.6b) & Pipeline Wave 2 + honest Max Drawdown label
    expect(stratSrc).toContain("is-draggable");
    expect(stratSrc).toContain("Interactive Strategy Builder");
    expect(stratSrc).toContain("Live BTC market advisor");
    expect(stratSrc).toContain("Top 10 ROI (Live)");
    expect(stratSrc).toContain("wrx-strat-rules-pane");
    expect(stratSrc).toContain("wrx-strat-morph-bar");
    expect(stratSrc).toContain("Comparison Winner Matrix");
    expect(stratSrc).toContain("wrx-forward-badge");
    expect(stratSrc).toContain("vs Wide");
    expect(pipeSrc).toContain("PipeSignalEdge");
    expect(pipeSrc).toContain("Max Drawdown");
    expect(pipeSrc).toContain("wrx-pipe-edge-pulse");
  });

  it("enforces M5.8a WEN preset weights, SMA-seeded MACD, strict atrHighBps, voided backtest skip, and missing Mine CSS parity", () => {
    expect(CURVE_PRESET_BPS.center).toEqual([500, 1500, 6000, 1500, 500]);
    expect(CURVE_PRESET_BPS.trendUp).toEqual([500, 1000, 1500, 4500, 2500]);
    expect(CURVE_PRESET_BPS.trendDown).toEqual([2500, 4500, 1500, 1000, 500]);
    expect(CURVE_PRESET_BPS.tails).toEqual([4000, 1000, 0, 1000, 4000]);

    // Strict atrHighBps: calm bars with high atrHighBps MUST NOT fire highVol.
    const mildVolBars = Array.from({ length: 45 }, (_, i) => {
      const base = 90_000 + i * 20;
      return {
        time: 1_730_000_000 + i * 600,
        open: base,
        high: base + 190,
        low: base - 190,
        close: base + 170, // ~18.9 bps >= outerBps*0.92 (18.4), < atrHighBps (26)
      };
    });
    const strictPipe = sanitizePipeline(DEFAULT_PIPELINES[0]);
    const liveMild = evaluatePipelineLive(strictPipe, mildVolBars, {
      innerBps: 5,
      outerBps: 20,
    });
    expect(liveMild.readings.isHighVol).toBe(true);
    expect(liveMild.activeBranch).not.toBe("highVol");

    // MACD SMA-seeded check (length >= 35 produces full signal points)
    const macd = computeMacd(mildVolBars);
    expect(macd.macd.length).toBeGreaterThanOrEqual(9);
    expect(macd.signal.length).toBeGreaterThanOrEqual(1);

    // Backtest skips voided rounds (openPriceUsd = 0)
    const btWithVoid = backtestPipeline({
      pipeline: strictPipe,
      rounds: [
        {
          roundSlot: 901,
          start: mildVolBars[30].time,
          openPriceUsd: 0,
          closePriceUsd: 0,
          winningRange: 2,
          innerBps: 5,
          outerBps: 20,
        },
        {
          roundSlot: 902,
          start: mildVolBars[31].time,
          openPriceUsd: 90_000,
          closePriceUsd: 90_000,
          winningRange: 2,
          innerBps: 5,
          outerBps: 20,
        },
      ],
      tenMinBars: mildVolBars,
    });
    expect(btWithVoid.roundsTested).toBe(1);

    // M5.8a CSS tokens & 10 WEN rules present
    expect(mineCss).toContain("--b-text:");
    expect(mineCss).toContain("--c-text:");
    expect(mineCss).toContain(".wrx-strat-lab-body::-webkit-scrollbar");
    expect(mineCss).toContain(".wrx-claim-pin-bar");
    expect(mineCss).toContain(".wrx-tape-head");
    expect(mineCss).toContain(".rmc-alert-dir");
    expect(mineCss).toContain(".wrx-journal-filter-empty");
  });

  it("enforces PR 1 Strategies & Pipeline 1:1 WEN parity (void hit denominator, ascending outcomes, template dedup, pipeline poolSol fallback, automate binding)", () => {
    // 1. simulateStrategyOnRounds: void rounds do not deflate exactHitPct, and ascending input still returns newest-first outcomes
    const hitAndVoidSim = simulateStrategyOnRounds([0, 0, 10000, 0, 0], 0.2, [
      {
        roundSlot: 101,
        phase: "settled",
        start: 1700000000,
        settledAt: 1700000600,
        winningRange: 2,
        code: "C",
        moveBps: 0,
        poolSol: 2,
        minerCount: 2,
        minerSat: 10,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      },
      {
        roundSlot: 102,
        phase: "void",
        start: 1700000600,
        settledAt: 1700001200,
        code: "",
        moveBps: 0,
        poolSol: 2,
        minerCount: 2,
        minerSat: 0,
        crowdShares: [0.2, 0.2, 0.2, 0.2, 0.2],
      },
    ]);
    expect(hitAndVoidSim.exactHitPct).toBeCloseTo(100, 4);
    expect(hitAndVoidSim.outcomes[0]?.slot).toBe("102");
    expect(hitAndVoidSim.outcomes[1]?.slot).toBe("101");

    // 2. backtestPipeline: missing totalCreditWeight falls back to poolSol instead of awarding 100% of minerSat
    const mildBars = Array.from({ length: 45 }, (_, i) => {
      const base = 90_000 + i * 10;
      return {
        time: 1_730_000_000 + i * 600,
        open: base,
        high: base + 40,
        low: base - 40,
        close: base + 10,
      };
    });
    const btPoolFallback = backtestPipeline({
      pipeline: sanitizePipeline(DEFAULT_PIPELINES[0]),
      rounds: [
        {
          roundSlot: 910,
          start: mildBars[31].time,
          openPriceUsd: 90_000,
          closePriceUsd: 90_000,
          winningRange: 2,
          innerBps: 5,
          outerBps: 20,
          poolSol: 10,
          minerSat: 100,
        },
      ],
      tenMinBars: mildBars,
    });
    expect(btPoolFallback.roundsTested).toBe(1);
    expect(btPoolFallback.estSat).toBeGreaterThan(0);
    expect(btPoolFallback.estSat).toBeLessThan(20);

    const stratSrc = readFileSync(
      new URL("./pages/mine/MineStrategiesPage.tsx", import.meta.url),
      "utf8",
    );
    const pipeSrc = readFileSync(
      new URL("./pages/mine/MineStrategyPipeline.tsx", import.meta.url),
      "utf8",
    );
    const wsSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    expect(stratSrc).toContain("nonVoidCommitted");
    expect(stratSrc).toContain("normId");
    expect(stratSrc).toContain("tenMinCandles.length >= 16");
    expect(pipeSrc).toContain("thDraft");
    expect(pipeSrc).toContain("var(--mine-qr-bg)");
    expect(pipeSrc).toContain("var(--mine-qr-fg)");
    expect(wsSrc).toContain("openAutomateDialog(strategyId, bucketsBps)");
  });

  it("enforces PR 2 Mine Schedule, Rolling Budget, Cutoff Rollover, Sessions Inline Top-Up & Depth Rail parity", () => {
    // 1. scheduleEntryClosed must evaluate against entryStartMs, NOT observation-shifted +10m slotMs
    const entryStart = 1_700_000_400_000;
    const nowWithinCutoffAndLead = entryStart + 600_000 - 80_000;
    expect(scheduleEntryClosed(entryStart, nowWithinCutoffAndLead)).toBe(true);
    expect(
      scheduleEntryClosed(entryStart + 600_000, nowWithinCutoffAndLead),
    ).toBe(false);

    // 2. shiftChooseOffsets shifts pinned Choose slots when toggling now <-> next
    expect(shiftChooseOffsets([0, 2, 5], "now", "next", 24)).toEqual([1, 4]);
    expect(shiftChooseOffsets([1, 4], "next", "now", 24)).toEqual([2, 5]);

    // 3. Rolling budget perRoundLamports for 0.1 SOL across 6r Balanced Wide is 0.05 SOL (50_000_000n)
    const rolling = computeMiningBudget({
      depositInput: "0.1",
      weightsBps: [2000, 2000, 2000, 2000, 2000],
      roundsCount: 6,
      consecutive: true,
    });
    expect(rolling.perRoundLamports).toBe(50_000_000n);

    const schedSrc = readFileSync(
      new URL("./pages/mine/MineScheduleGrid.tsx", import.meta.url),
      "utf8",
    );
    const recSrc = readFileSync(
      new URL("./pages/mine/MineRecordsPanel.tsx", import.meta.url),
      "utf8",
    );
    const depthSrc = readFileSync(
      new URL("./pages/mine/MineDepthRail.tsx", import.meta.url),
      "utf8",
    );
    const leftSrc = readFileSync(
      new URL("./pages/mine/MineLeftRail.tsx", import.meta.url),
      "utf8",
    );
    const compSrc = readFileSync(
      new URL("./pages/mine/MineComposer.tsx", import.meta.url),
      "utf8",
    );
    const wsSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );

    expect(schedSrc).toMatch(
      /scheduleEntryClosed\(\s*entrySlotMs,\s*nowMs\s*,?\s*\)/,
    );
    expect(wsSrc).toContain("effectiveEntrySlot");
    expect(wsSrc).toContain("hasChooseOffset");
    expect(wsSrc).toContain("sessionBudget.perRoundLamports");
    expect(recSrc).toContain("wrx-session-ticker-topup");
    expect(recSrc).toContain("stakingBlocked");
    expect(depthSrc).toContain("liveRaceInnerBps");
    expect(leftSrc).toContain("liveRaceInnerBps");
    expect(compSrc).toContain("feeReserveLamports");
  });

  it("enforces PR 3 final Mine sub-component parity across Journal, Share Card, Allocation modal, Swap, Alerts, Display, Shortcuts, and Bootstrap", () => {
    const analyticsSrc = readFileSync(
      new URL("./pages/mine/mine-journal-analytics.ts", import.meta.url),
      "utf8",
    );
    const recSrc = readFileSync(
      new URL("./pages/mine/MineRecordsPanel.tsx", import.meta.url),
      "utf8",
    );
    const jourSrc = readFileSync(
      new URL("./pages/mine/MineTradingJournal.tsx", import.meta.url),
      "utf8",
    );
    const shareSrc = readFileSync(
      new URL("./pages/mine/MineShareCardModal.tsx", import.meta.url),
      "utf8",
    );
    const assetsSrc = readFileSync(
      new URL("./pages/mine/MineAssetsPage.tsx", import.meta.url),
      "utf8",
    );
    const techSrc = readFileSync(
      new URL("./pages/mine/mine-technicals.ts", import.meta.url),
      "utf8",
    );
    const compSrc = readFileSync(
      new URL("./pages/mine/MineComposer.tsx", import.meta.url),
      "utf8",
    );
    const wsSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    const cssSrc = readFileSync(
      new URL("./pages/MineWorkspace.css", import.meta.url),
      "utf8",
    );

    expect(analyticsSrc).toContain("rawStart > 1_600_000_000");
    expect(recSrc).toContain(
      "journalRoundInputs(pastRounds, protoRoundBySlot)",
    );
    const leg = {
      roundSlot: 2438,
      shardId: 0,
      page: 0,
      entryRow: 0,
      entriesMask: 1,
      selection: 0,
      selectionCode: "A",
      solLamports: "11000000",
      satAtoms: "0",
      vestedSatAtoms: "0",
      btcAtoms: "0",
      solClaimed: true,
      btcClaimed: true,
      stakedSol: 0.012,
      exact: false,
    };
    const past = aggregatePastRounds(
      [],
      [],
      2439,
      [],
      [
        leg,
        {
          ...leg,
          entryRow: 1,
          entriesMask: 2,
          selection: 1,
          selectionCode: "B",
          exact: true,
        },
      ],
    );
    expect(journalRoundInputs(past, new Map())[0]).toMatchObject({
      committedSol: 0.024,
      exactStakeSol: 0.012,
    });
    expect(
      journalRoundInputs(
        [{ ...past[0], items: [], exactStakeLamports: 12000000n }],
        new Map(),
      )[0].exactStakeSol,
    ).toBe(0.012);
    expect(recSrc).toContain("onInspectUserRound?.(slot)");
    expect(jourSrc).toContain("wrx-journal-note-body");
    expect(jourSrc).toContain("wrx-journal-note-tag");
    expect(shareSrc).toContain("rewardDebtBtc");
    expect(shareSrc).toContain('label: "NET SOL"');
    expect(shareSrc).toContain("Mine Bitcoin & Satcoin every 10 minutes.");
    expect(assetsSrc).toContain("curvePoints: curvePoints.length >= 2");
    expect(techSrc).toContain("Array.isArray(rawBars)");
    const inboxSrc = readFileSync(
      new URL("./components/NotificationInboxPopover.tsx", import.meta.url),
      "utf8",
    );
    const uiPrefsSrc = readFileSync(
      new URL("./ui-preferences.tsx", import.meta.url),
      "utf8",
    );
    expect(compSrc).toContain("Swap on Jupiter");
    expect(compSrc).toContain("Graduating LP liquidity");
    expect(wsSrc).toContain("Position live · Round #");
    expect(inboxSrc).toContain("f-inbox-item");
    expect(uiPrefsSrc).toContain("resetDisplayLayout");
    expect(uiPrefsSrc).toContain("Reset layout");
    expect(wsSrc).toContain("Full settlement rules");
    expect(wsSrc).toContain("10m · 5 ranges (60s commit cutoff)");
    expect(cssSrc).toContain(".wrx-modal-distribution .mine-bin-group");
    expect(cssSrc).toContain(".wrx.fased-mine-root .is-tip");
    expect(cssSrc).toContain(".wrx.fased-mine-root .wrx-ap-item.is-warn");
  });
});
