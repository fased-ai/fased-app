import { type ReactNode, useEffect, useMemo, useState } from "react";
import { ShellFooterVersion } from "../../components/ShellFooterVersion";
import { ExternalLink } from "../../icons";
import { useUI } from "../../ui-preferences";
import type { FcodStakingState } from "../../wen-mining";

function formatCompactNum(val: number | null | undefined): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "—";
  if (val === 0) return "0";
  if (val >= 1_000_000) return `${(val / 1_000_000).toFixed(2)}M`;
  if (val >= 10_000) return `${(val / 1_000).toFixed(2)}K`;
  if (val >= 100) {
    return val.toLocaleString(undefined, { maximumFractionDigits: 2 });
  }
  return val.toLocaleString(undefined, { maximumFractionDigits: 4 });
}

function formatSupplyTag(raw: string | undefined, fallback: string): string {
  const s = (raw ?? "").trim();
  if (!s) return fallback;
  if (/^[0-9]+$/.test(s)) {
    const n = Number(s);
    if (Number.isFinite(n) && n >= 1_000_000) {
      return `${(n / 1_000_000).toFixed(n % 1_000_000 === 0 ? 0 : 1)}M`;
    }
    if (Number.isFinite(n) && n >= 1_000) {
      return `${(n / 1_000).toFixed(n % 1_000 === 0 ? 0 : 1)}K`;
    }
  }
  return s;
}

function formatDuration(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  if (s >= 86400) {
    const d = Math.floor(s / 86400);
    const h = Math.floor((s % 86400) / 3600);
    return `${d}d ${h}h`;
  }
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return m >= 60
    ? `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}m`
    : `${m}:${String(rem).padStart(2, "0")}`;
}

function parsePositiveAmount(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^(0|[1-9][0-9]*)(\.[0-9]{1,9})?$/.test(trimmed)) return null;
  const n = Number(trimmed);
  return Number.isFinite(n) && n > 0 ? n : null;
}

export function parseFcodAtoms(raw: string, decimals: number): bigint | null {
  const trimmed = raw.trim();
  if (!/^(0|[1-9][0-9]*)(\.[0-9]+)?$/.test(trimmed)) return null;
  const [whole, fracRaw = ""] = trimmed.split(".");
  const frac = fracRaw.slice(0, decimals).padEnd(decimals, "0");
  const scale = 10n ** BigInt(decimals);
  const atoms = BigInt(whole) * scale + BigInt(frac || "0");
  return atoms > 0n ? atoms : null;
}

function numberToAtomsBig(val: number, decimals: number): bigint {
  if (!Number.isFinite(val) || val <= 0) return 0n;
  const fixed = val.toFixed(decimals);
  const [whole, frac = ""] = fixed.split(".");
  const scale = 10n ** BigInt(decimals);
  return BigInt(whole || "0") * scale + BigInt(frac.padEnd(decimals, "0"));
}

/**
 * Computes live ERC-4626 xFCOD stake/unstake quotes in exact BigInt atoms
 * with ceiling exit-fee math matching on-chain custody & WEN FcodStakingPanel.
 */
export function computeFcodEstOut({
  configured,
  mode,
  amountInput,
  decimals,
  totalShares,
  effectiveAssetsFcod,
  exitFeeBps,
}: {
  configured: boolean;
  mode: "stake" | "unstake";
  amountInput: string;
  decimals: number;
  totalShares: number;
  effectiveAssetsFcod: number;
  exitFeeBps: number;
}): {
  out: number;
  fee: number;
  outAtoms: bigint;
  feeAtoms: bigint;
  symbol: "FCOD" | "xFCOD";
} | null {
  if (!configured) return null;
  const parsedAtoms = parseFcodAtoms(amountInput, decimals);
  if (parsedAtoms === null) return null;
  const VIRTUAL_SHARES = 1_000n;
  const VIRTUAL_ASSETS = 1_000n;
  const totalSharesAtoms = numberToAtomsBig(totalShares, decimals);
  const effectiveAssetsAtoms = numberToAtomsBig(effectiveAssetsFcod, decimals);
  const div = Math.pow(10, decimals);

  if (mode === "stake") {
    const outAtoms =
      (parsedAtoms * (totalSharesAtoms + VIRTUAL_SHARES)) /
      (effectiveAssetsAtoms + VIRTUAL_ASSETS);
    return {
      out: Number(outAtoms) / div,
      fee: 0,
      outAtoms,
      feeAtoms: 0n,
      symbol: "xFCOD",
    };
  }

  if (totalSharesAtoms === 0n || parsedAtoms > totalSharesAtoms) return null;
  const rem = totalSharesAtoms - parsedAtoms;
  const gross =
    rem === 0n
      ? effectiveAssetsAtoms
      : (parsedAtoms * (effectiveAssetsAtoms + VIRTUAL_ASSETS)) /
        (totalSharesAtoms + VIRTUAL_SHARES);
  const feeAtoms =
    rem === 0n || exitFeeBps <= 0
      ? 0n
      : (gross * BigInt(exitFeeBps) + 9999n) / 10000n;
  const outAtoms = gross > feeAtoms ? gross - feeAtoms : 0n;
  return {
    out: Number(outAtoms) / div,
    fee: Number(feeAtoms) / div,
    outAtoms,
    feeAtoms,
    symbol: "FCOD",
  };
}

function formatExactInput(val: number): string {
  if (!Number.isFinite(val) || val <= 0) return "";
  return val.toFixed(6).replace(/\.?0+$/, "");
}

function smoothCurve(
  pts: readonly { x: number; y: number }[],
  minY: number,
  maxY: number,
): string {
  if (!pts.length) return "";
  let d = `M${pts[0].x.toFixed(1)},${pts[0].y.toFixed(1)}`;
  const clampY = (y: number) => Math.max(minY, Math.min(maxY, y));
  for (let i = 0; i < pts.length - 1; i++) {
    const p0 = pts[Math.max(0, i - 1)];
    const p1 = pts[i];
    const p2 = pts[i + 1];
    const p3 = pts[Math.min(pts.length - 1, i + 2)];
    d += ` C${(p1.x + (p2.x - p0.x) / 6).toFixed(1)},${clampY(p1.y + (p2.y - p0.y) / 6).toFixed(1)} ${(p2.x - (p3.x - p1.x) / 6).toFixed(1)},${clampY(p2.y - (p3.y - p1.y) / 6).toFixed(1)} ${p2.x.toFixed(1)},${p2.y.toFixed(1)}`;
  }
  return d;
}

export function computeFcodApyPct({
  configured,
  isStreaming,
  annualizedApyPct,
  liveStreamRemainingFcod,
  effectiveAssetsFcod,
  streamEndTs,
  nowSec,
  totalBuybackFcod,
  buybacks,
  streamDays,
}: {
  configured: boolean;
  isStreaming: boolean;
  annualizedApyPct?: number | null;
  liveStreamRemainingFcod: number;
  effectiveAssetsFcod: number;
  streamEndTs: number;
  nowSec: number;
  totalBuybackFcod: number;
  buybacks: readonly { blockTime?: number }[];
  streamDays: number;
}): { apyPct: number | null; isHistorical: boolean } {
  if (
    configured &&
    isStreaming &&
    typeof annualizedApyPct === "number" &&
    Number.isFinite(annualizedApyPct) &&
    annualizedApyPct > 0.01
  ) {
    return { apyPct: Math.min(9999, annualizedApyPct), isHistorical: false };
  }
  if (
    configured &&
    isStreaming &&
    liveStreamRemainingFcod > 0 &&
    effectiveAssetsFcod > 0 &&
    streamEndTs > nowSec
  ) {
    const remSec = Math.max(60, streamEndTs - nowSec);
    const apy =
      (liveStreamRemainingFcod / effectiveAssetsFcod) *
      (31_536_000 / remSec) *
      100;
    if (Number.isFinite(apy) && apy > 0.01) {
      return { apyPct: Math.min(9999, apy), isHistorical: false };
    }
  }
  if (configured && totalBuybackFcod > 0 && effectiveAssetsFcod > 0) {
    const times = buybacks
      .map((b) => Number(b?.blockTime ?? 0))
      .filter((ts) => ts > 0);
    const spanDays =
      times.length >= 2
        ? Math.max(7, (Math.max(...times) - Math.min(...times)) / 86400 + 7)
        : Math.max(7, buybacks.length * (streamDays || 7));
    const apy =
      (totalBuybackFcod / effectiveAssetsFcod) * (365 / spanDays) * 100;
    if (Number.isFinite(apy) && apy > 0.01) {
      return { apyPct: Math.min(9999, apy), isHistorical: true };
    }
  }
  return { apyPct: null, isHistorical: false };
}

export interface MineFcodStakingPanelProps {
  fcodState: FcodStakingState | null;
  cluster: string;
  selectedWalletId: string;
  online: boolean;
  statusRail?: ReactNode;
  mainnetLocked: boolean;
  busy: boolean;
  error?: string;
  assetSwitcher: ReactNode;
  onDeposit: (amountFcod: number, amountAtoms?: string) => void;
  onRedeem: (amountXfcod: number, amountAtoms?: string) => void;
  onAddWallet?: () => void;
  onNavigateMine?: () => void;
}

export function MineFcodStakingPanel({
  fcodState,
  cluster,
  selectedWalletId,
  online,
  statusRail,
  mainnetLocked,
  busy,
  error = "",
  assetSwitcher,
  onDeposit,
  onRedeem,
  onAddWallet,
  onNavigateMine,
}: MineFcodStakingPanelProps) {
  const { t } = useUI();
  const [mode, setMode] = useState<"stake" | "unstake">("stake");
  const [midTab, setMidTab] = useState<"buybacks" | "policy">("buybacks");
  const [chartView, setChartView] = useState<"rate" | "buybacks">("rate");
  const [mobileTab, setMobileTab] = useState<"stake" | "rewards" | "pool">(
    "stake",
  );
  const [amountInput, setAmountInput] = useState("100");
  const [exactAtoms, setExactAtoms] = useState<string | null>(null);
  const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  const switchMode = (next: "stake" | "unstake") => {
    if (next === mode) return;
    setMode(next);
    setAmountInput("");
    setExactAtoms(null);
  };

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const hasWallet = Boolean(selectedWalletId);
  const configured = Boolean(fcodState?.configured);
  const paused = Boolean(fcodState?.paused);

  const policy = fcodState?.policy ?? {
    labSharePct: 95,
    fcodShareBaselinePct: 5,
    fcodShareTargetCeilingPct: 10,
    exitFeeBps: 25,
    streamDays: 7,
    totalSupplyRemaining: "700M",
    burnedSupply: "300M",
  };

  const activeSupplyTag = formatSupplyTag(policy.totalSupplyRemaining, "700M");
  const burnedSupplyTag = formatSupplyTag(policy.burnedSupply, "300M");

  const exitFeeBps = fcodState?.exitFeeBps ?? policy.exitFeeBps ?? 25;
  const exitFeePctLabel = (exitFeeBps / 100).toFixed(2);
  const streamEndTs = fcodState?.streamEndTs ?? 0;
  const streamRemainingFcod = fcodState?.streamRemainingFcod ?? 0;
  const streamDurationSecs = Math.max(
    1,
    fcodState?.streamDurationSecs ?? (policy.streamDays || 7) * 86400,
  );
  const isStreaming =
    configured && streamRemainingFcod > 0 && streamEndTs > nowSec;

  useEffect(() => {
    if (!isStreaming) return;
    const now = Math.floor(Date.now() / 1000);
    setNowSec(now);
    const intervalMs = streamEndTs - now >= 3600 ? 5000 : 1000;
    const timer = window.setInterval(() => {
      if (typeof document === "undefined" || !document.hidden) {
        setNowSec(Math.floor(Date.now() / 1000));
      }
    }, intervalMs);
    return () => window.clearInterval(timer);
  }, [isStreaming, streamEndTs]);

  const observedAtSec = fcodState?.observedAt ?? 0;
  const baseEffectiveAssetsFcod = fcodState?.effectiveAssetsFcod ?? 0;
  const xfcodSupply = fcodState?.xfcodSupply ?? 0;
  const totalShares =
    typeof fcodState?.totalShares === "number" && fcodState.totalShares > 0
      ? fcodState.totalShares
      : xfcodSupply;
  const fcodDecimals =
    typeof fcodState?.decimals === "number" &&
    fcodState.decimals > 0 &&
    fcodState.decimals <= 12
      ? fcodState.decimals
      : 9;
  const virtualUnits = 1_000 / Math.pow(10, fcodDecimals);

  // Live 1s stream projection matching WEN's FcodStakingPanel so effectiveAssets & rate advance smoothly while streaming.
  let liveStreamDelta = 0;
  if (isStreaming && observedAtSec > 0 && streamEndTs > observedAtSec) {
    const elapsedSinceObs = Math.max(
      0,
      Math.min(nowSec, streamEndTs) - observedAtSec,
    );
    const remAtObs = Math.max(1, streamEndTs - observedAtSec);
    liveStreamDelta = streamRemainingFcod * (elapsedSinceObs / remAtObs);
  }
  const effectiveAssetsFcod = baseEffectiveAssetsFcod + liveStreamDelta;
  const liveStreamRemainingFcod = Math.max(
    0,
    streamRemainingFcod - liveStreamDelta,
  );
  const baseExchangeRate =
    configured &&
    typeof fcodState?.exchangeRate === "number" &&
    Number.isFinite(fcodState.exchangeRate) &&
    fcodState.exchangeRate > 0
      ? fcodState.exchangeRate
      : 1;
  const exchangeRate =
    configured && liveStreamDelta > 0 && totalShares + virtualUnits > 0
      ? (effectiveAssetsFcod + virtualUnits) / (totalShares + virtualUnits)
      : baseExchangeRate;
  const rateText = exchangeRate.toFixed(6);
  const appreciationPct = (exchangeRate - 1) * 100;
  const showAppreciation = configured && appreciationPct > 0.005;

  const totalPooledFcod = effectiveAssetsFcod + liveStreamRemainingFcod;
  const walletFcod = fcodState?.walletFcodBalance ?? 0;
  const walletXfcod = fcodState?.walletXfcodBalance ?? 0;
  const walletPositionFcod =
    liveStreamDelta > 0 && walletXfcod > 0
      ? walletXfcod * exchangeRate
      : (fcodState?.walletPositionFcod ?? walletXfcod * exchangeRate);

  // Honest real share percentage (never multiplied or inflated)
  const realWalletSharePct =
    configured && hasWallet && totalShares > 0 && walletXfcod > 0
      ? Math.min(100, Math.max(0, (walletXfcod / totalShares) * 100))
      : configured &&
          hasWallet &&
          typeof fcodState?.walletSharePct === "number" &&
          fcodState.walletSharePct > 0
        ? Math.min(100, fcodState.walletSharePct)
        : 0;

  // Honest annualized APY directly from Go backend remaining-stream calculation,
  // with historical buyback annualized fallback when live stream is idle (matching WEN).
  const buybacks = useMemo(
    () => (Array.isArray(fcodState?.buybacks) ? fcodState.buybacks : []),
    [fcodState?.buybacks],
  );
  const chartBuybacks = useMemo(() => [...buybacks].reverse(), [buybacks]);
  const totalBuybackSol = fcodState?.totalBuybackSol ?? 0;
  const totalBuybackFcod = fcodState?.totalBuybackFcod ?? 0;

  const { apyPct: fcodApyPct, isHistorical: isHistoricalApy } =
    computeFcodApyPct({
      configured,
      isStreaming,
      annualizedApyPct: fcodState?.annualizedApyPct,
      liveStreamRemainingFcod,
      effectiveAssetsFcod,
      streamEndTs,
      nowSec,
      totalBuybackFcod,
      buybacks,
      streamDays: policy.streamDays || 7,
    });
  const fcodApyLabel =
    fcodApyPct !== null
      ? `${fcodApyPct >= 100 ? fcodApyPct.toFixed(0) : fcodApyPct.toFixed(1)}%`
      : "—";

  // Plot ONLY real on-chain rate history points (or verified Launch -> Live endpoints; zero synthetic curves)
  const ratePoints = useMemo(() => {
    const raw = Array.isArray(fcodState?.rateHistory)
      ? fcodState.rateHistory.filter(
          (p) => Number.isFinite(p.rate) && p.rate > 0,
        )
      : [];
    if (raw.length >= 2) {
      return raw.map((pt, i) => ({
        label:
          pt.ts > 0
            ? new Date(pt.ts * 1000).toISOString().slice(5, 10)
            : i === 0
              ? "Launch"
              : `#${i + 1}`,
        rate: pt.rate,
      }));
    }
    return [
      { label: "Launch", rate: 1 },
      { label: configured ? "Live" : "Baseline", rate: exchangeRate },
    ];
  }, [fcodState?.rateHistory, configured, exchangeRate]);

  const parsedAmount = parsePositiveAmount(amountInput);
  const sourceBalance = mode === "stake" ? walletFcod : walletXfcod;

  const validAmount = useMemo(() => {
    if (!configured || !hasWallet || mainnetLocked || parsedAmount === null) {
      return false;
    }
    if (mode === "stake") {
      return !paused && parsedAmount >= 1 && parsedAmount <= walletFcod + 1e-9;
    }
    // Wave 3 fcode-staking: RedeemInstant is never gated by paused and vault dust floor is removed.
    return (
      parsedAmount > 0 &&
      parsedAmount <= walletXfcod + 1e-9 &&
      totalShares > 0 &&
      parsedAmount <= totalShares + 1e-9
    );
  }, [
    configured,
    hasWallet,
    mainnetLocked,
    parsedAmount,
    mode,
    paused,
    walletFcod,
    walletXfcod,
    totalShares,
  ]);

  const estOut = useMemo(
    () =>
      computeFcodEstOut({
        configured,
        mode,
        amountInput,
        decimals: fcodDecimals,
        totalShares,
        effectiveAssetsFcod,
        exitFeeBps,
      }),
    [
      configured,
      mode,
      amountInput,
      fcodDecimals,
      totalShares,
      effectiveAssetsFcod,
      exitFeeBps,
    ],
  );

  const projectedSharePct = useMemo(() => {
    if (!configured || parsedAmount === null || !estOut) return null;
    if (mode === "stake") {
      const nextSup = totalShares + estOut.out;
      if (nextSup <= 0) return null;
      return Math.min(100, ((walletXfcod + estOut.out) / nextSup) * 100);
    }
    if (
      parsedAmount > walletXfcod + 1e-9 ||
      parsedAmount > totalShares + 1e-9
    ) {
      return null;
    }
    const nextSup = Math.max(0, totalShares - parsedAmount);
    if (nextSup <= 1e-9) return 0;
    return Math.min(
      100,
      (Math.max(0, walletXfcod - parsedAmount) / nextSup) * 100,
    );
  }, [configured, parsedAmount, estOut, mode, totalShares, walletXfcod]);

  const applyPct = (pct: number) => {
    const rawAtomsStr =
      mode === "stake"
        ? fcodState?.walletFcodAtoms
        : fcodState?.walletXfcodAtoms;
    const scale = 10n ** BigInt(fcodDecimals);
    if (rawAtomsStr && /^[0-9]+$/.test(rawAtomsStr)) {
      const balAtoms = BigInt(rawAtomsStr);
      if (balAtoms <= 0n) return;
      let targetAtoms = pct >= 100 ? balAtoms : (balAtoms * BigInt(pct)) / 100n;
      if (mode === "stake" && balAtoms >= scale && targetAtoms < scale) {
        targetAtoms = scale;
      }
      if (targetAtoms > 0n) {
        const whole = targetAtoms / scale;
        const frac = (targetAtoms % scale)
          .toString()
          .padStart(fcodDecimals, "0")
          .replace(/0+$/, "");
        setAmountInput(frac ? `${whole}.${frac}` : `${whole}`);
        setExactAtoms(targetAtoms.toString());
        return;
      }
    }
    if (sourceBalance <= 0) return;
    let target = pct >= 100 ? sourceBalance : (sourceBalance * pct) / 100;
    if (mode === "stake" && sourceBalance >= 1 && target < 1) {
      target = 1;
    }
    if (target > 0) {
      setExactAtoms(null);
      setAmountInput(formatExactInput(target));
    }
  };

  const streamRemSec = isStreaming ? Math.max(0, streamEndTs - nowSec) : 0;
  const streamElapsedPct = isStreaming
    ? Math.min(
        100,
        Math.max(
          4,
          Math.round(
            ((streamDurationSecs - Math.min(streamDurationSecs, streamRemSec)) /
              streamDurationSecs) *
              100,
          ),
        ),
      )
    : 0;

  // Ring displays real wallet vault share when user holds xFCOD, else honest policy baseline flow %
  const showWalletRing = configured && hasWallet && realWalletSharePct > 0;
  const ringPct = showWalletRing
    ? realWalletSharePct
    : policy.fcodShareBaselinePct;
  const ringR = 24;
  const ringC = 2 * Math.PI * ringR;
  const ringArc = Math.max(
    ringPct > 0 ? 3.5 : 0,
    (Math.min(100, Math.max(0, ringPct)) / 100) * ringC,
  );

  const showRate = chartView === "rate" || chartBuybacks.length === 0;
  const W = 520;
  const H = 104;
  const padL = 8;
  const padR = 8;
  const padT = 12;
  const padB = 20;
  const plotW = W - padL - padR;
  const plotH = H - padT - padB;

  const minR = Math.min(1, ...ratePoints.map((p) => p.rate));
  const maxR = Math.max(1.01, ...ratePoints.map((p) => p.rate));
  const spanR = Math.max(0.001, maxR - minR);
  const stepX = ratePoints.length > 1 ? plotW / (ratePoints.length - 1) : 0;
  const rateCoords = ratePoints.map((pt, i) => ({
    ...pt,
    x: padL + i * stepX,
    y: padT + plotH - ((pt.rate - minR) / spanR) * plotH,
  }));
  const rateCurveD = smoothCurve(rateCoords, padT, padT + plotH);
  const rateAreaD =
    rateCoords.length > 1
      ? `${rateCurveD} L${rateCoords[rateCoords.length - 1].x.toFixed(1)},${(padT + plotH).toFixed(1)} L${rateCoords[0].x.toFixed(1)},${(padT + plotH).toFixed(1)} Z`
      : "";

  const maxBuybackFcod = Math.max(
    1,
    ...chartBuybacks.map((b) => b.fcodBought ?? 0),
  );
  const slotW = plotW / Math.max(1, chartBuybacks.length);
  const barW = Math.max(8, Math.min(28, slotW * 0.62));

  const hovRate =
    showRate && hoveredIdx !== null && rateCoords[hoveredIdx]
      ? rateCoords[hoveredIdx]
      : null;
  const hovBuyback =
    !showRate && hoveredIdx !== null && chartBuybacks[hoveredIdx]
      ? chartBuybacks[hoveredIdx]
      : null;

  return (
    <>
      {/* 1. Slim Sticky Top Bar */}
      <div className="wrx-portfolio-topbar wrx-stake-topbar">
        <div className="wrx-portfolio-topbar-left">
          {assetSwitcher}
          {!configured && (
            <span className="wrx-lifecycle-badge is-bootstrap">
              {t("Preview")}
            </span>
          )}
          {configured && paused && (
            <span className="wrx-lifecycle-badge is-paused">{t("Paused")}</span>
          )}
        </div>

        <div className="wrx-stake-topbar-kpis" aria-label="FCOD vault summary">
          <span className="wrx-assets-kpi-item" title="xFCOD exchange rate">
            <span>Exchange rate</span>
            <b>
              {rateText}
              {showAppreciation && (
                <small className="wrx-kpi-delta wrx-lb-pos">
                  {" "}
                  +{appreciationPct.toFixed(2)}%
                </small>
              )}
            </b>
          </span>
          <span
            className="wrx-assets-kpi-item"
            title="Instant redeem exit fee retained by remaining stakers"
          >
            <span>Exit fee</span>
            <b>{exitFeePctLabel}%</b>
          </span>
          <span
            className="wrx-assets-kpi-item"
            title="Your xFCOD share balance"
          >
            <span>xFCOD</span>
            <b>
              {configured && hasWallet ? formatCompactNum(walletXfcod) : "—"}
            </b>
          </span>
          <span className="wrx-assets-kpi-item">
            <span>Value</span>
            <b className={walletPositionFcod > 0 ? "wrx-lb-pos" : undefined}>
              {configured && hasWallet
                ? `${formatCompactNum(walletPositionFcod)} FCOD`
                : "—"}
            </b>
          </span>
        </div>

        <div className="wrx-portfolio-topbar-right">
          {configured && fcodState?.vaultAddress && (
            <a
              className="wrx-icon-btn wrx-topbar-ico-btn"
              href={`https://solscan.io/account/${encodeURIComponent(fcodState.vaultAddress)}${solscanCluster}`}
              target="_blank"
              rel="noreferrer"
              aria-label="Solscan"
              title="Solscan"
            >
              <ExternalLink size={14} aria-hidden="true" />
            </a>
          )}
          {hasWallet && onNavigateMine && (
            <button
              type="button"
              className="wrx-primary wrx-asset-mine-cta"
              onClick={onNavigateMine}
            >
              {t("Mine →")}
            </button>
          )}
        </div>
      </div>

      <div className="wrx-stake-mobile-tabs-bar">
        <div
          className="wrx-proto-toggle wrx-stake-mobile-tabs"
          role="group"
          aria-label="Staking views"
        >
          <button
            type="button"
            aria-pressed={mobileTab === "stake"}
            onClick={() => setMobileTab("stake")}
          >
            {t("Stake")}
          </button>
          <button
            type="button"
            aria-pressed={mobileTab === "rewards"}
            onClick={() => setMobileTab("rewards")}
          >
            Rewards
          </button>
          <button
            type="button"
            aria-pressed={mobileTab === "pool"}
            onClick={() => setMobileTab("pool")}
          >
            {t("Pool")}
          </button>
        </div>
      </div>

      {/* 2. 3-Column Independently Scrollable FCOD Staking Deck */}
      <div
        className="wrx-stake-deck mine-stake-deck"
        data-mobile-tab={mobileTab}
      >
        {/* LEFT COLUMN: Position + Vault */}
        <aside
          className="wrx-stake-left mine-stake-left"
          aria-label="FCOD staking position"
        >
          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>{t("Position")}</h2>
            </header>
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>xFCOD</dt>
                  <dd>
                    {configured && hasWallet
                      ? formatCompactNum(walletXfcod)
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Value</dt>
                  <dd
                    className={
                      walletPositionFcod > 0 ? "wrx-lb-pos" : undefined
                    }
                  >
                    {configured && hasWallet
                      ? `${formatCompactNum(walletPositionFcod)} FCOD`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Wallet</dt>
                  <dd>
                    {configured && hasWallet
                      ? `${formatCompactNum(walletFcod)} FCOD`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>Vault share</dt>
                  <dd>
                    {configured && hasWallet
                      ? `${realWalletSharePct.toFixed(2)}%`
                      : "—"}
                  </dd>
                </div>
              </dl>
            </div>
          </article>

          <article className="wrx-card wrx-asset-left-card">
            <header className="wrx-asset-side-head">
              <h2>{t("Vault")}</h2>
              <span className="wrx-asset-head-val">
                {policy.labSharePct}% / {policy.fcodShareBaselinePct}%
              </span>
            </header>
            <div className="wrx-asset-block">
              <dl className="wrx-asset-dl">
                <div>
                  <dt>{t("Total pooled")}</dt>
                  <dd>
                    {configured
                      ? `${formatCompactNum(totalPooledFcod)} FCOD`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>{t("Rewards funded")}</dt>
                  <dd
                    className={
                      configured && (fcodState?.totalRewardsFunded ?? 0) > 0
                        ? "wrx-lb-pos"
                        : undefined
                    }
                  >
                    {configured
                      ? `${formatCompactNum(fcodState?.totalRewardsFunded ?? 0)} FCOD`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>{t("Exit fees kept")}</dt>
                  <dd>
                    {configured
                      ? `${formatCompactNum(fcodState?.totalExitFeesRetained ?? 0)} FCOD`
                      : "—"}
                  </dd>
                </div>
                {configured && (
                  <div>
                    <dt>Funding epochs</dt>
                    <dd>{fcodState?.epochCount ?? 0}</dd>
                  </div>
                )}
                <div>
                  <dt>{t("Buyback SOL")}</dt>
                  <dd
                    className={totalBuybackSol > 0 ? "wrx-lb-pos" : undefined}
                  >
                    {totalBuybackSol > 0
                      ? `${totalBuybackSol.toFixed(2)} SOL`
                      : "—"}
                  </dd>
                </div>
                <div>
                  <dt>{t("Est. xFCOD APY")}</dt>
                  <dd
                    className={fcodApyPct !== null ? "wrx-lb-pos" : undefined}
                    title={
                      isHistoricalApy
                        ? "Annualized from recorded FCOD buybacks (active stream idle)"
                        : undefined
                    }
                  >
                    {fcodApyLabel}
                  </dd>
                </div>
                <div>
                  <dt>{t("Supply")}</dt>
                  <dd>
                    {activeSupplyTag} / {burnedSupplyTag} burned
                  </dd>
                </div>
              </dl>
            </div>
            <div
              className="wrx-trust-strip"
              aria-label="FCOD vault verification links"
            >
              {configured && fcodState?.programId && (
                <a
                  href={`https://solscan.io/account/${encodeURIComponent(fcodState.programId)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  xFCOD Program ↗
                </a>
              )}
              {configured && fcodState?.vaultAddress && (
                <a
                  href={`https://solscan.io/account/${encodeURIComponent(fcodState.vaultAddress)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  Vault State ↗
                </a>
              )}
              {configured && fcodState?.xfcodMint && (
                <a
                  href={`https://solscan.io/token/${encodeURIComponent(fcodState.xfcodMint)}${solscanCluster}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  xFCOD Mint ↗
                </a>
              )}
              <a
                href="https://docs.fcode.ai/fcod"
                target="_blank"
                rel="noreferrer"
              >
                FCOD Policy ↗
              </a>
            </div>
          </article>
        </aside>

        {/* MIDDLE COLUMN: xFCOD Stream Conduit & Chart + Buybacks | Policy */}
        <div className="wrx-stake-mid mine-stake-mid">
          <section
            className="wrx-card wrx-chart-card"
            aria-label="Liquid xFCOD Vault"
          >
            <header>
              <h2>Liquid xFCOD Vault</h2>
              {isStreaming ? (
                <span className="wrx-stream-pill">
                  Streaming {formatCompactNum(liveStreamRemainingFcod)} FCOD ·{" "}
                  {formatDuration(streamRemSec)}
                </span>
              ) : (
                <span className="wrx-chart-sub-meta">
                  {t("Auto-compounding SPL share vault")}
                </span>
              )}
            </header>

            <div className="wrx-reward-row">
              <div>
                <strong className="wrx-big-num">
                  1 xFCOD = {rateText} <small>FCOD</small>
                  {showAppreciation && (
                    <small className="wrx-kpi-delta wrx-lb-pos">
                      +{appreciationPct.toFixed(2)}%
                    </small>
                  )}
                </strong>
              </div>
            </div>

            <div className="wrx-portfolio-econ-strip">
              <span title="Cumulative SOL deployed into FCOD buybacks across recorded epochs">
                <em>Cumulative buybacks</em>
                <b className={totalBuybackSol > 0 ? "wrx-lb-pos" : undefined}>
                  {totalBuybackSol > 0
                    ? `${totalBuybackSol.toFixed(2)} SOL`
                    : "—"}
                </b>
              </span>
              <span title="Annualized xFCOD yield from active remaining stream">
                <em>{t("Est. xFCOD APY")}</em>
                <b className={fcodApyPct !== null ? "wrx-lb-pos" : undefined}>
                  {fcodApyLabel}
                </b>
              </span>
              <span title="Total FCOD funded into the auto-compounding vault">
                <em>{t("FCOD funded")}</em>
                <b>
                  {configured
                    ? formatCompactNum(fcodState?.totalRewardsFunded ?? 0)
                    : "—"}
                </b>
              </span>
            </div>

            <div
              className={`wrx-stake-conduit-wrap${isStreaming ? " is-streaming" : ""}`}
            >
              <div
                className="wrx-stake-ring"
                title={
                  showWalletRing
                    ? `Your honest share of the xFCOD vault: ${realWalletSharePct.toFixed(2)}%`
                    : `Policy flow: ${policy.fcodShareBaselinePct}% baseline (up to ${policy.fcodShareTargetCeilingPct}% ceiling) over ${policy.streamDays} days`
                }
              >
                <svg
                  viewBox="0 0 64 64"
                  width={64}
                  height={64}
                  role="img"
                  aria-label={
                    showWalletRing
                      ? `${realWalletSharePct.toFixed(1)}% vault share`
                      : `${policy.fcodShareBaselinePct}% Lab buyback flow`
                  }
                >
                  <defs>
                    <linearGradient
                      id="wrxFcodRingGrad"
                      x1="0%"
                      y1="0%"
                      x2="100%"
                      y2="100%"
                    >
                      <stop offset="0%" stopColor="var(--mine-w2-violet)" />
                      <stop offset="55%" stopColor="var(--mine-w2-sky)" />
                      <stop offset="100%" stopColor="var(--mine-w2-pos)" />
                    </linearGradient>
                  </defs>
                  <circle
                    cx="32"
                    cy="32"
                    r={ringR}
                    fill="none"
                    stroke="var(--wt-border)"
                    strokeWidth="5.5"
                  />
                  {ringArc > 0 && (
                    <circle
                      cx="32"
                      cy="32"
                      r={ringR}
                      fill="none"
                      stroke="url(#wrxFcodRingGrad)"
                      strokeWidth="5.5"
                      strokeLinecap="round"
                      strokeDasharray={`${ringArc.toFixed(2)} ${ringC.toFixed(2)}`}
                      transform="rotate(-90 32 32)"
                    />
                  )}
                </svg>
                <div className="wrx-stake-ring-val">
                  <b>
                    {showWalletRing
                      ? `${realWalletSharePct.toFixed(1)}%`
                      : `${policy.fcodShareBaselinePct}%`}
                  </b>
                  <span>{showWalletRing ? "Share" : "Flow"}</span>
                </div>
              </div>

              <div className="wrx-stake-conduit-main">
                <div className="wrx-stake-conduit-head">
                  <span className="wrx-stake-conduit-node">
                    <i className="is-sat" aria-hidden="true" />
                    FCOD
                  </span>
                  <span className="wrx-stake-conduit-meta">
                    {isStreaming ? (
                      <>
                        <i className="wrx-stake-live-dot" aria-hidden="true" />
                        <b>{formatDuration(streamRemSec)}</b>
                        {` · ${formatCompactNum(liveStreamRemainingFcod)} FCOD`}
                      </>
                    ) : (
                      <span>
                        {policy.fcodShareBaselinePct}% buybacks →{" "}
                        {policy.streamDays}d xFCOD stream
                      </span>
                    )}
                  </span>
                  <span className="wrx-stake-conduit-node">
                    <i className="is-xfcod" aria-hidden="true" />
                    xFCOD
                  </span>
                </div>
                <div
                  className="wrx-stake-conduit-track"
                  role="progressbar"
                  aria-label="7-day FCOD buyback stream progress"
                  aria-valuenow={streamElapsedPct}
                  aria-valuemin={0}
                  aria-valuemax={100}
                >
                  <div
                    className="wrx-stake-conduit-fill is-fcod"
                    style={{
                      width: `${Math.max(isStreaming ? 8 : 0, streamElapsedPct)}%`,
                    }}
                  >
                    {isStreaming && (
                      <span
                        className="wrx-stake-conduit-spark"
                        aria-hidden="true"
                      />
                    )}
                  </div>
                </div>
                <div className="wrx-stake-conduit-foot">
                  <span>{policy.streamDays}-day linear release</span>
                  <span>
                    {configured
                      ? `${formatCompactNum(fcodState?.totalRewardsFunded ?? 0)} FCOD funded`
                      : `${exitFeePctLabel}% instant exit fee → stakers`}
                  </span>
                </div>
              </div>
            </div>

            <div className="wrx-stake-inflow-wrap">
              <div className="wrx-stake-inflow-head">
                <div
                  className="wrx-proto-toggle wrx-side-mini-toggle"
                  role="group"
                  aria-label="Vault chart view"
                >
                  <button
                    type="button"
                    aria-pressed={showRate}
                    onClick={() => {
                      setChartView("rate");
                      setHoveredIdx(null);
                    }}
                  >
                    Rate
                  </button>
                  {chartBuybacks.length > 0 && (
                    <button
                      type="button"
                      aria-pressed={!showRate}
                      onClick={() => {
                        setChartView("buybacks");
                        setHoveredIdx(null);
                      }}
                    >
                      Buybacks
                    </button>
                  )}
                </div>
                {hovRate ? (
                  <span className="wrx-chart-hover-chip">
                    {hovRate.label} · 1 xFCOD = {hovRate.rate.toFixed(6)} FCOD
                  </span>
                ) : hovBuyback ? (
                  <span className="wrx-chart-hover-chip">
                    Epoch #{hovBuyback.epoch ?? "—"} · +
                    {formatCompactNum(hovBuyback.fcodBought)} FCOD
                  </span>
                ) : (
                  <span className="wrx-proto-muted">
                    {showRate
                      ? configured
                        ? `1.0000 → ${exchangeRate.toFixed(4)} FCOD`
                        : "Preview baseline · 1.0000 FCOD"
                      : `${chartBuybacks.length} epochs`}
                  </span>
                )}
              </div>

              {showRate ? (
                <svg
                  className="wrx-asset-svg wrx-interactive-svg wrx-stake-inflow-svg"
                  viewBox={`0 0 ${W} ${H}`}
                  role="img"
                  aria-label="xFCOD exchange rate curve"
                  onMouseLeave={() => setHoveredIdx(null)}
                  onMouseMove={(e) => {
                    const rect = e.currentTarget.getBoundingClientRect();
                    if (!rect.width) return;
                    const sx = ((e.clientX - rect.left) / rect.width) * W;
                    const idx = Math.max(
                      0,
                      Math.min(
                        rateCoords.length - 1,
                        Math.round((sx - padL) / Math.max(1, stepX)),
                      ),
                    );
                    setHoveredIdx(idx);
                  }}
                >
                  <defs>
                    <linearGradient
                      id="wrxFcodRateStroke"
                      x1="0%"
                      y1="0%"
                      x2="100%"
                      y2="0%"
                    >
                      <stop offset="0%" stopColor="var(--mine-w2-violet)" />
                      <stop offset="55%" stopColor="var(--mine-w2-sky)" />
                      <stop offset="100%" stopColor="var(--mine-w2-pos)" />
                    </linearGradient>
                    <linearGradient
                      id="wrxFcodRateArea"
                      x1="0%"
                      y1="0%"
                      x2="0%"
                      y2="100%"
                    >
                      <stop
                        offset="0%"
                        stopColor="var(--mine-w2-pos)"
                        stopOpacity="0.24"
                      />
                      <stop
                        offset="100%"
                        stopColor="var(--mine-w2-violet)"
                        stopOpacity="0"
                      />
                    </linearGradient>
                  </defs>
                  {rateAreaD && (
                    <path d={rateAreaD} fill="url(#wrxFcodRateArea)" />
                  )}
                  {rateCoords.length > 1 && (
                    <path
                      d={rateCurveD}
                      fill="none"
                      stroke="url(#wrxFcodRateStroke)"
                      strokeWidth="2.2"
                      strokeLinecap="round"
                    />
                  )}
                  {hovRate && (
                    <line
                      x1={hovRate.x}
                      y1={padT}
                      x2={hovRate.x}
                      y2={padT + plotH}
                      stroke="var(--wt-text)"
                      strokeWidth="1"
                      strokeDasharray="2 2"
                      opacity="0.35"
                    />
                  )}
                  {rateCoords.map((pt, i) => {
                    const isHov = hoveredIdx === i;
                    const isLast = i === rateCoords.length - 1;
                    return (
                      <g key={`${pt.label}-${i}`}>
                        {(isHov || isLast) && (
                          <circle
                            cx={pt.x}
                            cy={pt.y}
                            r={isHov ? "7" : "6"}
                            fill="var(--mine-w2-pos)"
                            opacity="0.24"
                          />
                        )}
                        <circle
                          cx={pt.x}
                          cy={pt.y}
                          r={isHov ? "3.6" : isLast ? "3.1" : "2.2"}
                          fill={
                            isLast ? "var(--mine-w2-pos)" : "var(--mine-w2-sky)"
                          }
                          stroke="var(--wt-surface)"
                          strokeWidth="1"
                        />
                      </g>
                    );
                  })}
                  <line
                    x1={padL}
                    y1={padT + plotH}
                    x2={W - padR}
                    y2={padT + plotH}
                    stroke="var(--wt-border)"
                    strokeWidth="1"
                  />
                  <text
                    x={padL}
                    y={H - 4}
                    fill="var(--wt-muted)"
                    fontSize="9.5"
                  >
                    {rateCoords[0]?.label ?? "Launch"} (1.0000)
                  </text>
                  <text
                    x={W - padR}
                    y={H - 4}
                    textAnchor="end"
                    fill="var(--mine-w2-pos)"
                    fontSize="9.5"
                    fontWeight="600"
                  >
                    {exchangeRate.toFixed(4)} FCOD
                  </text>
                </svg>
              ) : (
                <svg
                  className="wrx-asset-svg wrx-interactive-svg wrx-stake-inflow-svg"
                  viewBox={`0 0 ${W} ${H}`}
                  role="img"
                  aria-label="Recent FCOD buyback epochs"
                  onMouseLeave={() => setHoveredIdx(null)}
                  onMouseMove={(e) => {
                    const rect = e.currentTarget.getBoundingClientRect();
                    if (!rect.width) return;
                    const sx = ((e.clientX - rect.left) / rect.width) * W;
                    const idx = Math.max(
                      0,
                      Math.min(
                        chartBuybacks.length - 1,
                        Math.floor((sx - padL) / slotW),
                      ),
                    );
                    setHoveredIdx(idx);
                  }}
                >
                  <defs>
                    <linearGradient
                      id="wrxFcodBarGrad"
                      x1="0%"
                      y1="0%"
                      x2="0%"
                      y2="100%"
                    >
                      <stop
                        offset="0%"
                        stopColor="var(--mine-w2-violet)"
                        stopOpacity="0.95"
                      />
                      <stop
                        offset="55%"
                        stopColor="var(--mine-w2-sky)"
                        stopOpacity="0.76"
                      />
                      <stop
                        offset="100%"
                        stopColor="var(--mine-w2-pos)"
                        stopOpacity="0.22"
                      />
                    </linearGradient>
                  </defs>
                  {chartBuybacks.map((b, i) => {
                    const v = b.fcodBought ?? 0;
                    const h = Math.max(4, (v / maxBuybackFcod) * plotH);
                    const x = padL + i * slotW + (slotW - barW) / 2;
                    const y = padT + plotH - h;
                    const isHov = hoveredIdx === i;
                    return (
                      <g key={b.signature || i}>
                        <rect
                          x={x}
                          y={y}
                          width={barW}
                          height={h}
                          rx="3"
                          fill="url(#wrxFcodBarGrad)"
                          opacity={
                            hoveredIdx === null ? "0.9" : isHov ? "1" : "0.42"
                          }
                        >
                          <title>{`Epoch #${b.epoch ?? i + 1}: +${formatCompactNum(v)} FCOD`}</title>
                        </rect>
                      </g>
                    );
                  })}
                  <line
                    x1={padL}
                    y1={padT + plotH}
                    x2={W - padR}
                    y2={padT + plotH}
                    stroke="var(--wt-border)"
                    strokeWidth="1"
                  />
                  <text
                    x={padL}
                    y={H - 4}
                    fill="var(--wt-muted)"
                    fontSize="9.5"
                  >
                    #{chartBuybacks[0]?.epoch ?? 1}
                  </text>
                  <text
                    x={W - padR}
                    y={H - 4}
                    textAnchor="end"
                    fill="var(--wt-muted)"
                    fontSize="9.5"
                  >
                    #
                    {chartBuybacks[chartBuybacks.length - 1]?.epoch ??
                      chartBuybacks.length}
                  </text>
                </svg>
              )}
            </div>
          </section>

          <div className="wrx-portfolio-mid-head">
            <div
              className="wrx-proto-toggle wrx-assets-tabs"
              role="group"
              aria-label="FCOD vault details"
            >
              <button
                type="button"
                aria-pressed={midTab === "buybacks"}
                onClick={() => setMidTab("buybacks")}
              >
                {t("Buybacks")}
                {buybacks.length > 0 && (
                  <span className="wrx-tab-count">{buybacks.length}</span>
                )}
              </button>
              <button
                type="button"
                aria-pressed={midTab === "policy"}
                onClick={() => setMidTab("policy")}
              >
                {t("Policy")}
              </button>
            </div>
            {midTab === "buybacks" && totalBuybackSol > 0 && (
              <span className="wrx-proto-muted">
                {totalBuybackSol.toFixed(2)} SOL → +
                {formatCompactNum(totalBuybackFcod)} FCOD
              </span>
            )}
          </div>

          <div className="wrx-card wrx-portfolio-records">
            {midTab === "buybacks" ? (
              buybacks.length > 0 ? (
                <div className="wrx-entry-table-scroll">
                  <table
                    className="wrx-entry-table wrx-proto-table"
                    aria-label="Recent FCOD buybacks"
                  >
                    <thead>
                      <tr>
                        <th>{t("Epoch")}</th>
                        <th>{t("Period")}</th>
                        <th>{t("Net Lab")}</th>
                        <th>{t("SOL")}</th>
                        <th>{t("Streamed")}</th>
                        <th>{t("Proof")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {buybacks.map((b, idx) => (
                        <tr key={b.signature || idx}>
                          <th scope="row">#{b.epoch ?? idx + 1}</th>
                          <td>
                            {b.period ||
                              (b.blockTime > 0
                                ? new Date(b.blockTime * 1000)
                                    .toISOString()
                                    .slice(0, 10)
                                : "—")}
                          </td>
                          <td>
                            {b.netLabSol && b.netLabSol > 0
                              ? `${b.netLabSol.toFixed(2)} SOL`
                              : "—"}
                          </td>
                          <td>
                            {b.solSpent > 0
                              ? `${b.solSpent.toFixed(2)} SOL`
                              : "—"}
                          </td>
                          <td className="wrx-lb-pos">
                            +{formatCompactNum(b.fcodBought)} FCOD
                          </td>
                          <td>
                            {b.signature ? (
                              <a
                                className="wrx-icon-btn wrx-icon-btn-sm"
                                href={`https://solscan.io/tx/${encodeURIComponent(b.signature)}${solscanCluster}`}
                                target="_blank"
                                rel="noreferrer"
                                aria-label="Open buyback transaction on Solscan"
                                title={b.signature}
                              >
                                <ExternalLink size={12} aria-hidden="true" />
                              </a>
                            ) : (
                              "—"
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p className="wrx-muted-line">
                  {t("No FCOD buyback epochs recorded yet.")}
                </p>
              )
            ) : (
              <dl className="wrx-dense-dl">
                <div>
                  <dt>Protocol split</dt>
                  <dd>
                    {policy.labSharePct}% Lab / {policy.fcodShareBaselinePct}%
                    FCOD buybacks (up to {policy.fcodShareTargetCeilingPct}%)
                  </dd>
                </div>
                <div>
                  <dt>Release window</dt>
                  <dd>{policy.streamDays}-day linear stream into xFCOD rate</dd>
                </div>
                <div>
                  <dt>Instant exit fee</dt>
                  <dd>
                    {exitFeePctLabel}% ({exitFeeBps} bps) retained by stakers
                  </dd>
                </div>
                <div>
                  <dt>Token supply</dt>
                  <dd>
                    {activeSupplyTag} active · {burnedSupplyTag} burned
                  </dd>
                </div>
              </dl>
            )}
          </div>
        </div>

        {/* RIGHT COLUMN: Sticky Deposit | Redeem Composer */}
        <aside
          className="wrx-card wrx-stake-right mine-stake-right"
          aria-label="FCOD vault composer"
        >
          {!configured ? (
            <div className="wrx-stake-composer-body mine-stake-composer-body">
              <div className="wrx-fcod-preview">
                <span className="wrx-lifecycle-badge is-bootstrap">
                  Preview
                </span>
                <h3>FCOD → xFCOD Share Vault</h3>
                <dl className="wrx-dense-dl">
                  <div>
                    <dt>Receipt</dt>
                    <dd>Liquid xFCOD (SPL)</dd>
                  </div>
                  <div>
                    <dt>{t("Flow")}</dt>
                    <dd>
                      {policy.labSharePct}/{policy.fcodShareBaselinePct} (to{" "}
                      {policy.fcodShareTargetCeilingPct}%)
                    </dd>
                  </div>
                  <div>
                    <dt>{t("Exit fee")}</dt>
                    <dd>{exitFeePctLabel}% → Stakers</dd>
                  </div>
                  <div>
                    <dt>{t("Stream")}</dt>
                    <dd>{policy.streamDays} days linear</dd>
                  </div>
                  <div>
                    <dt>{t("Supply")}</dt>
                    <dd>
                      {activeSupplyTag} active / {burnedSupplyTag} burned
                    </dd>
                  </div>
                </dl>
                <a
                  className="wrx-primary wrx-fcod-docs-cta"
                  href="https://docs.fcode.ai/fcod"
                  target="_blank"
                  rel="noreferrer"
                >
                  {t("FCOD Policy")}{" "}
                  <ExternalLink size={13} aria-hidden="true" />
                </a>
              </div>
            </div>
          ) : (
            <>
              <div
                className="wrx-composer-tabs"
                role="group"
                aria-label="FCOD staking mode"
              >
                <button
                  type="button"
                  aria-pressed={mode === "stake"}
                  onClick={() => switchMode("stake")}
                >
                  {t("Stake")}
                </button>
                <button
                  type="button"
                  aria-pressed={mode === "unstake"}
                  onClick={() => switchMode("unstake")}
                >
                  Unstake
                </button>
              </div>
              <div className="wrx-stake-composer-body mine-stake-composer-body">
                {!hasWallet ? (
                  <div className="wrx-empty">
                    <button
                      type="button"
                      className="wrx-primary"
                      onClick={onAddWallet}
                    >
                      {t("+ Add Mining Wallet")}
                    </button>
                  </div>
                ) : (
                  <>
                    <div className="wrx-amount-meta">
                      <span>{mode === "stake" ? t("Wallet") : "xFCOD"}</span>
                      <b>
                        {formatCompactNum(sourceBalance)}{" "}
                        {mode === "stake" ? "FCOD" : "xFCOD"}
                      </b>
                    </div>
                    <label className="wrx-amount">
                      {t("Amount")}
                      <input
                        name="fcodStakeAmount"
                        aria-label={
                          mode === "stake"
                            ? "Amount in FCOD"
                            : "Amount in xFCOD"
                        }
                        inputMode="decimal"
                        value={amountInput}
                        onChange={(e) => {
                          setExactAtoms(null);
                          setAmountInput(e.target.value);
                        }}
                      />
                      <span>{mode === "stake" ? "FCOD" : "xFCOD"}</span>
                    </label>
                    <div
                      className="wrx-pct-chips"
                      role="group"
                      aria-label="Quick FCOD percentage"
                    >
                      {[25, 50, 75].map((pct) => (
                        <button
                          key={pct}
                          type="button"
                          disabled={busy || sourceBalance <= 0}
                          onClick={() => applyPct(pct)}
                        >
                          {pct}%
                        </button>
                      ))}
                      <button
                        type="button"
                        disabled={busy || sourceBalance <= 0}
                        onClick={() => applyPct(100)}
                      >
                        Max
                      </button>
                    </div>
                    {projectedSharePct !== null && (
                      <div
                        className="wrx-stake-preview-box"
                        title="Projected share of the xFCOD vault after this transaction"
                      >
                        <div className="wrx-stake-preview-head">
                          <span>Vault share</span>
                          <b>
                            {realWalletSharePct.toFixed(2)}% →{" "}
                            <span
                              className={
                                projectedSharePct >= realWalletSharePct
                                  ? "wrx-lb-pos"
                                  : undefined
                              }
                            >
                              {projectedSharePct.toFixed(2)}%
                            </span>
                          </b>
                        </div>
                        <div className="wrx-stake-preview-track">
                          <i
                            style={{
                              width: `${Math.max(projectedSharePct > 0 ? 3 : 0, Math.min(100, projectedSharePct))}%`,
                            }}
                          />
                        </div>
                      </div>
                    )}
                    <dl className="wrx-dense-dl">
                      <div>
                        <dt>{t("Est. receive")}</dt>
                        <dd className="wrx-lb-pos">
                          {estOut
                            ? `${formatCompactNum(estOut.out)} ${estOut.symbol}`
                            : "—"}
                        </dd>
                      </div>
                      {mode === "unstake" && estOut && estOut.fee > 0 && (
                        <div>
                          <dt>
                            {t("Exit fee")} ({exitFeePctLabel}%)
                          </dt>
                          <dd>{formatCompactNum(estOut.fee)} FCOD</dd>
                        </div>
                      )}
                      {mode === "stake" && (
                        <div>
                          <dt>{t("Minimum")}</dt>
                          <dd>1 FCOD</dd>
                        </div>
                      )}
                    </dl>
                    {error && (
                      <div className="wrx-err" role="alert">
                        {error}
                      </div>
                    )}
                    {mode === "stake" && fcodState && walletFcod < 1 && (
                      <p
                        className="wrx-muted-line"
                        style={{ margin: "4px 0 0", fontSize: 12 }}
                      >
                        {walletFcod === 0
                          ? "Acquire at least 1 FCOD to stake."
                          : "Minimum stake is 1 FCOD."}
                      </p>
                    )}
                  </>
                )}
              </div>
              {hasWallet && (
                <div className="wrx-composer-foot">
                  <button
                    type="button"
                    className="wrx-primary wrx-desktop-review"
                    disabled={busy || !validAmount || parsedAmount === null}
                    onClick={() => {
                      if (parsedAmount === null) return;
                      if (mode === "stake") {
                        onDeposit(parsedAmount, exactAtoms ?? undefined);
                      } else {
                        onRedeem(parsedAmount, exactAtoms ?? undefined);
                      }
                    }}
                  >
                    {busy
                      ? mode === "stake"
                        ? t("Staking…")
                        : "Unstaking…"
                      : mode === "stake" && paused
                        ? "Vault paused"
                        : mode === "stake"
                          ? "Stake FCOD"
                          : "Unstake xFCOD"}
                  </button>
                </div>
              )}
            </>
          )}
        </aside>
      </div>

      {/* 3. Pinned Bottom Telemetry Bar */}
      <footer
        className="wrx-telemetry-bar wrx-assets-telemetry wrx-stake-telemetry"
        role="region"
        aria-label="FCOD staking status bar"
      >
        {statusRail ?? (
          <span
            className="wt-status-dot-item"
            title={
              configured
                ? online
                  ? t("Connected")
                  : t("Offline")
                : t("Preview")
            }
          >
            <i
              className={`wt-status-dot ${configured && online ? "is-ok" : "is-warn"}`}
              aria-hidden="true"
            />
            {!configured ? (
              <span className="wt-status-dot-alert">{t("Preview")}</span>
            ) : !online ? (
              <span className="wt-status-dot-alert">{t("Offline")}</span>
            ) : null}
          </span>
        )}
        <span className="wrx-tel-item">
          {t("Pooled")}{" "}
          {configured ? `${formatCompactNum(totalPooledFcod)} FCOD` : "—"}
        </span>
        {configured && (
          <span className="wrx-tel-item wrx-tel-hide-md">
            {t("Epochs")} {fcodState?.epochCount ?? 0}
          </span>
        )}
        <span className="wrx-tel-group-right">
          <span className="wrx-tel-item wrx-tel-hide-md">
            {t("Rate")} {rateText}
          </span>
          <span className="wrx-tel-item">
            {t("Exit")} {exitFeePctLabel}%
          </span>
          <ShellFooterVersion />
        </span>
      </footer>
    </>
  );
}
