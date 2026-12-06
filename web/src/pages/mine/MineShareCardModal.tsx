import { useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { useUI } from "../../ui-preferences";

export interface ShareCardPayload {
  title?: string;
  walletShort: string;
  rank?: number | null;
  rounds: number;
  hitPct: string;
  netSolLabel: string;
  satLabel: string;
  btcLabel: string;
  bestStreak?: number;
  clusterLabel?: string;
  curvePoints?: Array<number | { value: number; isHit?: boolean }>;
}

/**
 * Computes annualized live BTC APY (%) strictly from verified on-chain daily BTC rate
 * and live USD market prices. Returns null when any required input is absent or non-positive.
 */
export function computeLiveBtcApyPct({
  dailyPoolBtc,
  activeWensat,
  btcUsd,
  wensatUsd,
}: {
  dailyPoolBtc: number | null | undefined;
  activeWensat: number | null | undefined;
  btcUsd: number | null | undefined;
  wensatUsd: number | null | undefined;
}): number | null {
  const daily = Number(dailyPoolBtc);
  const active = Number(activeWensat);
  const btc = Number(btcUsd);
  const sat = Number(wensatUsd);
  if (!Number.isFinite(daily) || daily <= 0) return null;
  if (!Number.isFinite(active) || active <= 0) return null;
  if (!Number.isFinite(btc) || btc <= 0) return null;
  if (!Number.isFinite(sat) || sat <= 0) return null;
  const annualUsd = daily * 365 * btc;
  const tvlUsd = active * sat;
  if (tvlUsd <= 0) return null;
  const pct = (annualUsd / tvlUsd) * 100;
  return Number.isFinite(pct) && pct > 0 ? Math.min(9999, pct) : null;
}

export function formatApyPct(pct: number | null | undefined): string {
  if (pct === null || pct === undefined || !Number.isFinite(Number(pct))) {
    return "—";
  }
  const v = Number(pct);
  if (v >= 100) return `${v.toFixed(0)}%`;
  if (v >= 10) return `${v.toFixed(1)}%`;
  return `${v.toFixed(2)}%`;
}

const STREAM_DEC_RE = /^[0-9]+$/;
const STREAM_E18 = 1_000_000_000_000_000_000n;

/**
 * Pure WENSAT staking stream projection at `nowSec` matching upstream WEN `projectWensatStreamAt`.
 * Supports both WEN string/atom snapshots and Fased float `StakingOverviewResponse`.
 */
export function projectWensatStreamAt(
  stakingSnap: any,
  nowSec: number,
): {
  streamRemainingBtc: string;
  pendingBtcReward: string;
  claimableBtcAtoms: string;
} {
  if (stakingSnap?.staking) {
    const st = stakingSnap.staking;
    const fallbackRem =
      typeof st?.streamRemainingBtc === "string" &&
      STREAM_DEC_RE.test(st.streamRemainingBtc)
        ? st.streamRemainingBtc
        : "0";
    const fallbackPending =
      typeof stakingSnap?.pendingBtcReward === "string" &&
      STREAM_DEC_RE.test(stakingSnap.pendingBtcReward)
        ? stakingSnap.pendingBtcReward
        : "0";
    const fallbackClaimable =
      typeof stakingSnap?.claimableBtcAtoms === "string" &&
      STREAM_DEC_RE.test(stakingSnap.claimableBtcAtoms)
        ? stakingSnap.claimableBtcAtoms
        : "0";
    if (
      !Number.isFinite(stakingSnap.observedAtMs) ||
      !Number.isFinite(nowSec)
    ) {
      return {
        streamRemainingBtc: fallbackRem,
        pendingBtcReward: fallbackPending,
        claimableBtcAtoms: fallbackClaimable,
      };
    }
    let liveRem = BigInt(fallbackRem);
    const accAtObs =
      typeof st.accBtcPerSatE18 === "string" &&
      STREAM_DEC_RE.test(st.accBtcPerSatE18)
        ? BigInt(st.accBtcPerSatE18)
        : 0n;
    let liveAccE18 = accAtObs;
    const poolActive =
      typeof st.totalActiveStake === "string" &&
      STREAM_DEC_RE.test(st.totalActiveStake)
        ? BigInt(st.totalActiveStake)
        : 0n;
    const obsSec = BigInt(Math.floor(Number(stakingSnap.observedAtMs) / 1000));
    const curSec = BigInt(Math.floor(nowSec));
    const streamEnd =
      typeof st.streamEndTs === "string" && STREAM_DEC_RE.test(st.streamEndTs)
        ? BigInt(st.streamEndTs)
        : 0n;
    const effectiveEnd =
      stakingSnap.phase === 3 && liveRem > 0n && poolActive > 0n
        ? curSec
        : streamEnd;
    if (
      liveRem > 0n &&
      poolActive > 0n &&
      curSec > obsSec &&
      effectiveEnd > obsSec
    ) {
      const deltaRelease =
        curSec >= effectiveEnd
          ? liveRem
          : (liveRem * (curSec - obsSec)) / (effectiveEnd - obsSec);
      if (deltaRelease > 0n) {
        liveRem -= deltaRelease;
        liveAccE18 += (deltaRelease * STREAM_E18) / poolActive;
      }
    }
    const pos = stakingSnap.position;
    const posActive =
      typeof pos?.activeStake === "string" &&
      STREAM_DEC_RE.test(pos.activeStake)
        ? BigInt(pos.activeStake)
        : 0n;
    if (posActive > 0n) {
      const hasDebt =
        typeof pos?.rewardDebtBtc === "string" &&
        STREAM_DEC_RE.test(pos.rewardDebtBtc);
      if (hasDebt) {
        const rewardDebt = BigInt(pos.rewardDebtBtc);
        const unclaimed =
          typeof pos?.unclaimedBtc === "string" &&
          STREAM_DEC_RE.test(pos.unclaimedBtc)
            ? BigInt(pos.unclaimedBtc)
            : 0n;
        const gross = posActive * liveAccE18;
        const livePending =
          gross > rewardDebt ? (gross - rewardDebt) / STREAM_E18 : 0n;
        return {
          streamRemainingBtc: liveRem.toString(),
          pendingBtcReward: livePending.toString(),
          claimableBtcAtoms: (unclaimed + livePending).toString(),
        };
      }
      const incReward = (posActive * (liveAccE18 - accAtObs)) / STREAM_E18;
      return {
        streamRemainingBtc: liveRem.toString(),
        pendingBtcReward: (BigInt(fallbackPending) + incReward).toString(),
        claimableBtcAtoms: (BigInt(fallbackClaimable) + incReward).toString(),
      };
    }
    return {
      streamRemainingBtc: liveRem.toString(),
      pendingBtcReward: fallbackPending,
      claimableBtcAtoms: fallbackClaimable,
    };
  }

  const fallbackRemAtoms =
    typeof stakingSnap?.streamRemainingBtcAtoms === "string" &&
    STREAM_DEC_RE.test(stakingSnap.streamRemainingBtcAtoms)
      ? BigInt(stakingSnap.streamRemainingBtcAtoms)
      : (() => {
          const remNum = Number(stakingSnap?.streamRemainingBtc ?? 0);
          return Number.isFinite(remNum) && remNum > 0
            ? BigInt(Math.round(remNum * 1e8))
            : 0n;
        })();
  const fallbackClaimAtoms =
    typeof stakingSnap?.claimableBtcAtoms === "string" &&
    STREAM_DEC_RE.test(stakingSnap.claimableBtcAtoms)
      ? BigInt(stakingSnap.claimableBtcAtoms)
      : (() => {
          const claimNum = Number(stakingSnap?.claimableBtc ?? 0);
          return Number.isFinite(claimNum) && claimNum > 0
            ? BigInt(Math.round(claimNum * 1e8))
            : 0n;
        })();

  if (!stakingSnap || !Number.isFinite(nowSec)) {
    return {
      streamRemainingBtc: fallbackRemAtoms.toString(),
      pendingBtcReward: fallbackClaimAtoms.toString(),
      claimableBtcAtoms: fallbackClaimAtoms.toString(),
    };
  }

  const rawObs = Number(stakingSnap.observedAt ?? 0);
  const obsSecNum =
    rawObs > 1e12 ? Math.floor(rawObs / 1000) : Math.floor(rawObs);
  const curSecNum = Math.floor(nowSec);
  const poolActiveAtoms =
    typeof stakingSnap.totalActiveSatAtoms === "string" &&
    STREAM_DEC_RE.test(stakingSnap.totalActiveSatAtoms)
      ? BigInt(stakingSnap.totalActiveSatAtoms)
      : (() => {
          const poolActiveNum = Number(stakingSnap.totalActiveSat ?? 0);
          return Number.isFinite(poolActiveNum) && poolActiveNum > 0
            ? BigInt(Math.round(poolActiveNum * 1e9))
            : 0n;
        })();
  const userActiveAtoms =
    typeof stakingSnap.userActiveSatAtoms === "string" &&
    STREAM_DEC_RE.test(stakingSnap.userActiveSatAtoms)
      ? BigInt(stakingSnap.userActiveSatAtoms)
      : (() => {
          const userActiveNum = Number(stakingSnap.userActiveSat ?? 0);
          return Number.isFinite(userActiveNum) && userActiveNum > 0
            ? BigInt(Math.round(userActiveNum * 1e9))
            : 0n;
        })();
  const streamEndNum = Number(stakingSnap.streamEndTs ?? 0);
  const effectiveEnd =
    stakingSnap.phase === 3 && fallbackRemAtoms > 0n && poolActiveAtoms > 0n
      ? curSecNum
      : streamEndNum;

  if (
    fallbackRemAtoms <= 0n ||
    poolActiveAtoms <= 0n ||
    obsSecNum <= 0 ||
    curSecNum <= obsSecNum ||
    effectiveEnd <= obsSecNum
  ) {
    return {
      streamRemainingBtc: fallbackRemAtoms.toString(),
      pendingBtcReward: fallbackClaimAtoms.toString(),
      claimableBtcAtoms: fallbackClaimAtoms.toString(),
    };
  }

  const obsBig = BigInt(obsSecNum);
  const curBig = BigInt(curSecNum);
  const endBig = BigInt(effectiveEnd);
  const deltaRelease =
    curBig >= endBig
      ? fallbackRemAtoms
      : (fallbackRemAtoms * (curBig - obsBig)) / (endBig - obsBig);
  const liveRem =
    fallbackRemAtoms > deltaRelease ? fallbackRemAtoms - deltaRelease : 0n;
  const userDelta =
    userActiveAtoms > 0n && poolActiveAtoms > 0n
      ? (deltaRelease * userActiveAtoms) / poolActiveAtoms
      : 0n;
  const liveClaimable = fallbackClaimAtoms + userDelta;
  return {
    streamRemainingBtc: liveRem.toString(),
    pendingBtcReward: liveClaimable.toString(),
    claimableBtcAtoms: liveClaimable.toString(),
  };
}

export function ShareNetworkIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.85"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="18" cy="5" r="3" />
      <circle cx="6" cy="12" r="3" />
      <circle cx="18" cy="19" r="3" />
      <path d="M8.6 13.5l6.8 4" />
      <path d="M15.4 6.5l-6.8 4" />
    </svg>
  );
}

export function renderMinerPerformanceCardCanvas(
  opts: Partial<ShareCardPayload> = {},
): HTMLCanvasElement | null {
  if (typeof document === "undefined") return null;
  const {
    title = "Fased · Satcoin",
    walletShort = "Miner",
    rank = null,
    rounds = 0,
    hitPct = "—",
    netSolLabel = "0 SOL",
    satLabel = "0",
    btcLabel = "0 BTC",
    bestStreak = 0,
    clusterLabel = "Solana",
    curvePoints = [],
  } = opts;
  const W = 1200;
  const H = 630;
  const canvas = document.createElement("canvas");
  canvas.width = W;
  canvas.height = H;
  const ctx = canvas.getContext("2d");
  if (!ctx) return null;

  const bgGrad = ctx.createLinearGradient(0, 0, W, H);
  bgGrad.addColorStop(0, "#0A0C10");
  bgGrad.addColorStop(0.55, "#0D1119");
  bgGrad.addColorStop(1, "#0F1218");
  ctx.fillStyle = bgGrad;
  ctx.fillRect(0, 0, W, H);

  const glow = ctx.createRadialGradient(W * 0.82, 84, 12, W * 0.82, 84, 380);
  glow.addColorStop(0, "rgba(229, 71, 106, 0.16)");
  glow.addColorStop(0.55, "rgba(47, 184, 140, 0.08)");
  glow.addColorStop(1, "rgba(10, 12, 16, 0)");
  ctx.fillStyle = glow;
  ctx.fillRect(0, 0, W, H);

  ctx.fillStyle = "#0F1218";
  ctx.fillRect(48, 48, W - 96, H - 96);

  const barGrad = ctx.createLinearGradient(48, 48, W - 48, 48);
  barGrad.addColorStop(0, "#E5476A");
  barGrad.addColorStop(0.55, "#33A9B8");
  barGrad.addColorStop(1, "#2FB88C");
  ctx.fillStyle = barGrad;
  ctx.fillRect(48, 48, W - 96, 4);

  ctx.fillStyle = "#E8ECF4";
  ctx.font = "700 30px ui-sans-serif, system-ui, -apple-system, sans-serif";
  ctx.fillText(title, 92, 118);

  ctx.fillStyle = "#8F98A8";
  ctx.font = "500 20px ui-monospace, SFMono-Regular, Menlo, monospace";
  const metaRight = `${walletShort}${rank ? `  ·  #${rank}` : ""}  ·  ${clusterLabel}`;
  const metaW = ctx.measureText(metaRight).width;
  ctx.fillText(metaRight, W - 92 - metaW, 116);

  ctx.fillStyle = "rgba(255,255,255,0.08)";
  ctx.fillRect(92, 146, W - 184, 1);

  const satDisplay = /WENSAT$/i.test(String(satLabel).trim())
    ? String(satLabel).trim()
    : `${satLabel} WENSAT`;

  // 4-up compact KPI strip + gradient performance curve panel when >= 2 curve points exist
  const normalizedCurve = Array.isArray(curvePoints)
    ? curvePoints
        .map((pt) =>
          typeof pt === "number"
            ? { value: pt, isHit: true }
            : { value: Number(pt?.value), isHit: Boolean(pt?.isHit) },
        )
        .filter((pt) => Number.isFinite(pt.value))
    : [];

  if (normalizedCurve.length >= 2) {
    const topCells = [
      { label: "HIT RATE", value: hitPct, color: "#2FB88C" },
      {
        label: "WENSAT",
        value: satDisplay.replace(/\s*WENSAT$/i, ""),
        color: "#E8ECF4",
      },
      {
        label: "BTC EARNED",
        value: btcLabel.replace(/\s*BTC$/i, ""),
        color: "#33A9B8",
      },
      { label: "STREAK", value: `${bestStreak}`, color: "#F5B841" },
    ];
    const gap = 16;
    const colW = (W - 184 - gap * 3) / 4;
    topCells.forEach((cell, idx) => {
      const x = 92 + idx * (colW + gap);
      const y = 168;
      ctx.fillStyle = "#161A22";
      ctx.fillRect(x, y, colW, 112);

      ctx.fillStyle = "#8F98A8";
      ctx.font = "600 14px ui-sans-serif, system-ui, sans-serif";
      ctx.fillText(cell.label, x + 20, y + 36);

      ctx.fillStyle = cell.color;
      ctx.font = "700 34px ui-monospace, SFMono-Regular, Menlo, monospace";
      ctx.fillText(cell.value, x + 20, y + 86, colW - 40);
    });

    const cx0 = 92;
    const cy0 = 296;
    const cw = W - 184;
    const ch = 214;
    ctx.fillStyle = "#161A22";
    ctx.fillRect(cx0, cy0, cw, ch);

    ctx.fillStyle = "#8F98A8";
    ctx.font = "600 14px ui-sans-serif, system-ui, sans-serif";
    ctx.fillText(`CUMULATIVE WENSAT  ·  ${rounds} ROUNDS`, cx0 + 24, cy0 + 34);
    const subRight = `NET ${netSolLabel}`;
    ctx.font = "600 15px ui-monospace, SFMono-Regular, Menlo, monospace";
    ctx.fillStyle = "#C8D0DE";
    ctx.fillText(
      subRight,
      cx0 + cw - 24 - ctx.measureText(subRight).width,
      cy0 + 34,
    );

    const vals = normalizedCurve.map((p) => p.value);
    const minV = Math.min(0, ...vals);
    const maxV = Math.max(0.01, ...vals);
    const span = Math.max(0.0001, maxV - minV);
    const padX = 28;
    const padTop = 58;
    const padBot = 36;
    const plotW = cw - padX * 2;
    const plotH = ch - padTop - padBot;
    const coords = normalizedCurve.map((p, i) => ({
      x: cx0 + padX + (i / (normalizedCurve.length - 1)) * plotW,
      y: cy0 + padTop + plotH - ((p.value - minV) / span) * plotH,
      isHit: p.isHit,
    }));

    const areaGrad = ctx.createLinearGradient(
      0,
      cy0 + padTop,
      0,
      cy0 + padTop + plotH,
    );
    areaGrad.addColorStop(0, "rgba(47, 184, 140, 0.28)");
    areaGrad.addColorStop(0.55, "rgba(51, 169, 184, 0.12)");
    areaGrad.addColorStop(1, "rgba(51, 169, 184, 0)");
    ctx.beginPath();
    ctx.moveTo(coords[0].x, coords[0].y);
    for (let i = 1; i < coords.length; i++)
      ctx.lineTo(coords[i].x, coords[i].y);
    ctx.lineTo(coords[coords.length - 1].x, cy0 + padTop + plotH);
    ctx.lineTo(coords[0].x, cy0 + padTop + plotH);
    ctx.closePath();
    ctx.fillStyle = areaGrad;
    ctx.fill();

    const lineGrad = ctx.createLinearGradient(
      cx0 + padX,
      0,
      cx0 + cw - padX,
      0,
    );
    lineGrad.addColorStop(0, "#62C0CC");
    lineGrad.addColorStop(0.5, "#33A9B8");
    lineGrad.addColorStop(1, "#2FB88C");
    ctx.beginPath();
    ctx.moveTo(coords[0].x, coords[0].y);
    for (let i = 1; i < coords.length; i++)
      ctx.lineTo(coords[i].x, coords[i].y);
    ctx.strokeStyle = "rgba(51, 169, 184, 0.2)";
    ctx.lineWidth = 9;
    ctx.lineJoin = "round";
    ctx.lineCap = "round";
    ctx.stroke();
    ctx.strokeStyle = lineGrad;
    ctx.lineWidth = 3.5;
    ctx.stroke();

    const last = coords[coords.length - 1];
    ctx.beginPath();
    ctx.arc(last.x, last.y, 12, 0, Math.PI * 2);
    ctx.fillStyle = "rgba(47, 184, 140, 0.26)";
    ctx.fill();
    ctx.beginPath();
    ctx.arc(last.x, last.y, 5.5, 0, Math.PI * 2);
    ctx.fillStyle = "#2FB88C";
    ctx.fill();

    const baseY = cy0 + ch - 18;
    ctx.fillStyle = "rgba(255,255,255,0.08)";
    ctx.fillRect(cx0 + padX, baseY, plotW, 1);
    coords.forEach((pt) => {
      ctx.fillStyle = pt.isHit ? "#2FB88C" : "#E5476A";
      ctx.fillRect(pt.x - 1.5, baseY - 7, 3, 7);
    });
  } else {
    const cells = [
      { label: "HIT RATE", value: hitPct, color: "#2FB88C" },
      { label: "MINED", value: satDisplay, color: "#E8ECF4" },
      { label: "EARNED", value: btcLabel, color: "#33A9B8" },
      {
        label: "NET SOL",
        value: netSolLabel,
        color:
          netSolLabel.startsWith("−") || netSolLabel.startsWith("-")
            ? "#E5476A"
            : "#2FB88C",
      },
      { label: "ROUNDS", value: String(rounds), color: "#E8ECF4" },
      { label: "BEST STREAK", value: `${bestStreak}`, color: "#E8ECF4" },
    ];

    const colW = (W - 184 - 40) / 3;
    const rowH = 144;
    cells.forEach((cell, idx) => {
      const col = idx % 3;
      const row = Math.floor(idx / 3);
      const x = 92 + col * (colW + 20);
      const y = 180 + row * (rowH + 20);
      ctx.fillStyle = "#161A22";
      ctx.fillRect(x, y, colW, rowH);

      ctx.fillStyle = "#8F98A8";
      ctx.font = "600 16px ui-sans-serif, system-ui, sans-serif";
      ctx.fillText(cell.label, x + 24, y + 42);

      ctx.fillStyle = cell.color;
      ctx.font = "700 38px ui-monospace, SFMono-Regular, Menlo, monospace";
      ctx.fillText(cell.value, x + 24, y + 104, colW - 48);
    });
  }

  ctx.fillStyle = "#8F98A8";
  ctx.font = "500 20px ui-sans-serif, system-ui, sans-serif";
  ctx.fillText(
    "Keep 90%+ of your SOL. Mine Bitcoin & Satcoin every 10 minutes.",
    92,
    H - 82,
  );
  ctx.fillStyle = "#E5476A";
  ctx.font = "600 20px ui-monospace, SFMono-Regular, Menlo, monospace";
  const urlText = "wen.network";
  ctx.fillText(urlText, W - 92 - ctx.measureText(urlText).width, H - 82);

  return canvas;
}

export function renderMinerPerformanceCardDataUrl(
  opts: Partial<ShareCardPayload> = {},
): string | null {
  const canvas = renderMinerPerformanceCardCanvas(opts);
  if (!canvas) return null;
  try {
    return canvas.toDataURL("image/png");
  } catch {
    return null;
  }
}

async function copyMinerPerformanceCard(
  opts: Partial<ShareCardPayload>,
): Promise<"copied" | "blocked" | "unavailable"> {
  const canvas = renderMinerPerformanceCardCanvas(opts);
  if (!canvas) return "unavailable";
  const blob = await new Promise<Blob | null>((resolve) =>
    canvas.toBlob(resolve, "image/png"),
  );
  if (!blob) return "unavailable";
  try {
    if (
      typeof navigator !== "undefined" &&
      navigator.clipboard &&
      typeof ClipboardItem !== "undefined"
    ) {
      await navigator.clipboard.write([
        new ClipboardItem({ "image/png": blob }),
      ]);
      return "copied";
    }
  } catch {
    return "blocked";
  }
  return "unavailable";
}

async function downloadMinerPerformanceCard(
  opts: Partial<ShareCardPayload>,
): Promise<"downloaded" | "unavailable"> {
  const canvas = renderMinerPerformanceCardCanvas(opts);
  if (!canvas) return "unavailable";
  const blob = await new Promise<Blob | null>((resolve) =>
    canvas.toBlob(resolve, "image/png"),
  );
  if (!blob) return "unavailable";
  const walletSlug =
    String(opts.walletShort ?? "card").replace(/[^a-zA-Z0-9]/g, "") || "card";
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `fased-miner-${walletSlug}.png`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  return "downloaded";
}

export function MineShareCardModal({
  payload,
  onClose,
}: {
  payload: ShareCardPayload;
  onClose: () => void;
}) {
  const { t } = useUI();
  const [copyState, setCopyState] = useState<"idle" | "copied" | "blocked">(
    "idle",
  );
  const [saved, setSaved] = useState(false);

  const previewUrl = useMemo(
    () => renderMinerPerformanceCardDataUrl(payload),
    [payload],
  );

  const tweetText = `${payload.title ?? "Fased · Satcoin"} | ${payload.hitPct} hit rate · ${payload.satLabel} WENSAT · ${payload.btcLabel} · ${payload.netSolLabel} (${payload.rounds} rounds)${payload.rank ? ` · Rank #${payload.rank}` : ""}\nhttps://wen.network`;
  const xIntentUrl = `https://x.com/intent/tweet?text=${encodeURIComponent(tweetText)}`;

  const handleCopy = async () => {
    const status = await copyMinerPerformanceCard(payload);
    if (status === "copied") {
      setCopyState("copied");
      window.setTimeout(() => setCopyState("idle"), 2200);
    } else {
      setCopyState("blocked");
      window.setTimeout(() => setCopyState("idle"), 2600);
    }
  };

  const handleDownload = async () => {
    const status = await downloadMinerPerformanceCard(payload);
    if (status === "downloaded") {
      setSaved(true);
      window.setTimeout(() => setSaved(false), 2200);
    }
  };

  return (
    <Dialog
      onClose={onClose}
      title={t("Share Performance")}
      className="mine-dialog"
    >
      <div className="wrx-share-modal">
        <div className="wrx-share-preview-frame">
          {previewUrl ? (
            <img
              className="wrx-share-preview-img"
              src={previewUrl}
              alt={`${payload.title ?? "Satcoin"} performance card`}
              width={600}
              height={315}
            />
          ) : (
            <p className="wrx-muted-line">{t("Preview unavailable.")}</p>
          )}
        </div>
        <div className="wrx-share-actions">
          <button
            type="button"
            className="wrx-share-action-btn"
            onClick={() => void handleCopy()}
          >
            {copyState === "copied"
              ? t("Copied ✓")
              : copyState === "blocked"
                ? t("Copy blocked — download")
                : t("Copy PNG")}
          </button>
          <button
            type="button"
            className="wrx-primary wrx-share-action-btn"
            onClick={() => void handleDownload()}
          >
            {saved ? t("Saved PNG ✓") : t("Download PNG")}
          </button>
          <a
            className="wrx-share-action-btn"
            href={xIntentUrl}
            target="_blank"
            rel="noreferrer"
          >
            {t("Post on X ↗")}
          </a>
        </div>
      </div>
    </Dialog>
  );
}
