import { useState } from "react";
import {
  Check,
  Clock3,
  Copy,
  ExternalLink,
  Layers,
  SlidersHorizontal,
} from "../../icons";
import type {
  ClaimableRoundItem,
  PortfolioResponse,
  RoundTelemetry,
  StakingOverviewResponse,
  StrategyPreset,
} from "../../mining-lv1x";
import {
  MineAllocationCurve,
  MinePresetIcon,
  RANGE_LABELS,
  RANGE_NAMES,
} from "../MineAllocationCurve";
import { formatCompactNum } from "./MineLeftRail";
import { MineClaimsPanel } from "./MineRecordsPanel";

export type ComposerTab = "mine" | "claim" | "swap";

const RANGE_TEXT = [
  "var(--wt-danger)",
  "var(--wt-warn)",
  "var(--wt-muted)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

interface MineComposerProps {
  composerTab: ComposerTab;
  onComposerTabChange: (tab: ComposerTab) => void;
  presets: StrategyPreset[];
  presetId: string;
  weightsBps: number[];
  selectedBucket: number | null;
  highlightRange?: number | null;
  round?: RoundTelemetry;
  roundsCount: number;
  startMode: "now" | "next" | "plus2";
  onStartModeChange: (m: "now" | "next" | "plus2") => void;
  onQuickRounds: (n: number) => void;
  onOpenScheduleGrid: () => void;
  amountStr: string;
  onAmountChange: (v: string) => void;
  walletSolBalance: number;
  selectedWalletId: string;
  onSelectPreset: (p: StrategyPreset) => void;
  onCurveRebalance: (idx: number, bps: number) => void;
  onOpenAllocationModal: (focusBucket?: number) => void;
  onShareCurve: () => void;
  onOpenSaveStrategy: () => void;
  onOpenRules: () => void;
  onPrimarySubmit: () => void;
  onClaimAsset: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: () => void;
  onClaimStakingBtc: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onCopyAddress: (label: string, addr: string) => void;
  onOpenJupiter: () => void;
  portfolio: PortfolioResponse | null;
  staking: StakingOverviewResponse | null;
  claimBadgeCount: number;
  countdownSec: number;
  cluster: string;
  mainnetLocked: boolean;
  mainnetGateNote?: string;
  mintAddress: string;
  poolAddress?: string;
  lpSol?: number;
  lpSat?: number;
  busy: boolean;
  notice: string;
  error: string;
}

const MIN_PER_ROUND_SOL = 0.0505;
const POOL_GATE_SOL = 5;

function trimNum(v: number, dp = 3): string {
  if (!Number.isFinite(v) || v <= 0) return "0";
  return v.toFixed(dp).replace(/\.?0+$/, "");
}

function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr;
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

function formatCountdown(remainingSec: number): string {
  const safe = Math.max(0, Math.floor(remainingSec));
  const m = Math.floor(safe / 60);
  const s = safe % 60;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

function formatHm(ms: number): string {
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function getTzShort(): string {
  try {
    return (
      new Intl.DateTimeFormat("en-US", { timeZoneName: "short" })
        .formatToParts(Date.now())
        .find((p) => p.type === "timeZoneName")?.value ?? ""
    );
  } catch {
    return "";
  }
}

function ShareNetworkIcon() {
  return (
    <svg
      width="13"
      height="13"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="12.2" cy="3.5" r="1.7" />
      <circle cx="3.8" cy="8" r="1.7" />
      <circle cx="12.2" cy="12.5" r="1.7" />
      <path d="M5.3 7.2l5.4-2.9M5.3 8.8l5.4 2.9" />
    </svg>
  );
}

function InfoCircleIcon() {
  return (
    <svg
      width="13"
      height="13"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="8" cy="8" r="6.25" />
      <path d="M8 7.2v3.6" />
      <circle cx="8" cy="4.9" r="0.6" fill="currentColor" stroke="none" />
    </svg>
  );
}

export function MineComposer({
  composerTab,
  onComposerTabChange,
  presets,
  presetId,
  weightsBps,
  selectedBucket,
  highlightRange = null,
  round,
  roundsCount,
  startMode,
  onStartModeChange,
  onQuickRounds,
  onOpenScheduleGrid,
  amountStr,
  onAmountChange,
  walletSolBalance,
  selectedWalletId,
  onSelectPreset,
  onCurveRebalance,
  onOpenAllocationModal,
  onShareCurve,
  onOpenSaveStrategy,
  onOpenRules,
  onPrimarySubmit,
  onClaimAsset,
  onClaimAll,
  onClaimStakingBtc,
  onCloseNonce,
  onCopyAddress,
  onOpenJupiter,
  portfolio,
  staking,
  claimBadgeCount,
  countdownSec,
  cluster,
  mainnetLocked,
  mainnetGateNote,
  mintAddress,
  poolAddress = "",
  lpSol = 0,
  lpSat = 0,
  busy,
  notice,
  error,
}: MineComposerProps) {
  const [hoveredRange, setHoveredRange] = useState<number | null>(null);
  const [copiedKey, setCopiedKey] = useState("");

  const safeRounds = Math.max(1, roundsCount);
  const parsedTotal = Number(amountStr) || 0;
  const perRoundSol = parsedTotal > 0 ? parsedTotal / safeRounds : 0;
  const minTotalForRounds =
    Math.ceil(safeRounds * MIN_PER_ROUND_SOL * 1000) / 1000;
  const fullUpfrontSol =
    safeRounds > 1
      ? Math.ceil(
          safeRounds * Math.max(MIN_PER_ROUND_SOL, perRoundSol) * 1.15 * 1000,
        ) / 1000
      : minTotalForRounds;
  const hasSkipRisk =
    safeRounds > 1 && parsedTotal > 0 && perRoundSol < MIN_PER_ROUND_SOL;
  const feeBufferSol = 0.005;
  const fundingInsufficient =
    Boolean(selectedWalletId) &&
    walletSolBalance > 0 &&
    parsedTotal > 0 &&
    parsedTotal + feeBufferSol > walletSolBalance;
  const shortfallSol = fundingInsufficient
    ? Math.max(0.001, parsedTotal + feeBufferSol - walletSolBalance)
    : 0;
  const lpSpotSolPerSat = lpSol > 0 && lpSat > 0 ? lpSol / lpSat : 0;
  const lpTvlSol = lpSol > 0 ? lpSol * 2 : 0;

  const moveBps = round?.moveBps ?? 0;
  const innerBps = round?.innerBps ?? 5;
  const outerBps = round?.outerBps ?? 20;
  const liveRange =
    moveBps < -outerBps
      ? 0
      : moveBps < -innerBps
        ? 1
        : moveBps < innerBps
          ? 2
          : moveBps < outerBps
            ? 3
            : 4;

  const focusedRange = hoveredRange ?? highlightRange;
  const previewIdx = focusedRange ?? liveRange;
  const previewWeightBps = weightsBps[previewIdx] ?? 0;
  const previewMult = previewWeightBps > 0 ? 10000 / previewWeightBps : 0;

  const roundPeriodMs = 10 * 60 * 1000;
  const nowFloorMs = Math.floor(Date.now() / roundPeriodMs) * roundPeriodMs;
  const startOffset = startMode === "now" ? 0 : startMode === "next" ? 1 : 2;
  const schedStartMs = nowFloorMs + startOffset * roundPeriodMs;
  const schedEndMs = schedStartMs + safeRounds * roundPeriodMs;
  const tz = getTzShort();

  const poolSol = round?.totalPoolSol ?? 0;
  const poolGatePct = Math.min(100, (poolSol / POOL_GATE_SOL) * 100);
  const estSat =
    parsedTotal > 0
      ? (perRoundSol / Math.max(poolSol + perRoundSol, 0.5)) * 28.5 * safeRounds
      : 0;

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const raydiumUrl = mintAddress
    ? `https://raydium.io/swap/?inputMint=sol&outputMint=${encodeURIComponent(mintAddress)}`
    : "https://raydium.io/swap/";

  const triggerCopy = (key: string, label: string, addr: string) => {
    onCopyAddress(label, addr);
    setCopiedKey(key);
    window.setTimeout(() => setCopiedKey((c) => (c === key ? "" : c)), 1400);
  };

  return (
    <aside className="wt-wpanel mine-composer" aria-label="Mining composer">
      <div
        className="wt-tabs-underline mine-composer-tabs"
        role="tablist"
        aria-label="Composer mode"
      >
        <button
          type="button"
          role="tab"
          aria-selected={composerTab === "mine"}
          onClick={() => onComposerTabChange("mine")}
        >
          Mine
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={composerTab === "claim"}
          onClick={() => onComposerTabChange("claim")}
        >
          <span>Claim</span>
          {claimBadgeCount > 0 && (
            <em className="mine-tab-badge is-alert">{claimBadgeCount}</em>
          )}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={composerTab === "swap"}
          onClick={() => onComposerTabChange("swap")}
        >
          Swap
        </button>
      </div>

      {composerTab === "mine" && (
        <>
          <div className="mine-composer-body">
            <div className="mine-sec-head">
              <div className="mine-sec-title-group">
                <span className="mine-sec-title">Strategy</span>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title="Copy share curve URL"
                  aria-label="Share curve URL"
                  onClick={onShareCurve}
                >
                  <ShareNetworkIcon />
                </button>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title="Save strategy to library"
                  aria-label="Save strategy"
                  onClick={onOpenSaveStrategy}
                >
                  <Layers size={13} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title="Strategy & curve rules"
                  aria-label="Strategy info"
                  onClick={onOpenRules}
                >
                  <InfoCircleIcon />
                </button>
              </div>
            </div>

            <div
              className="mine-presets-grid"
              role="group"
              aria-label="Strategy presets"
            >
              {presets.slice(0, 6).map((p) => {
                const displayName =
                  p.id === "trend-up" || /^trend\s+up$/i.test(p.name)
                    ? "Trend ↑"
                    : p.id === "trend-down" || /^trend\s+down$/i.test(p.name)
                      ? "Trend ↓"
                      : p.name;
                return (
                  <button
                    key={p.id}
                    type="button"
                    className="mine-preset-btn"
                    aria-pressed={presetId === p.id}
                    onClick={() => onSelectPreset(p)}
                  >
                    <MinePresetIcon
                      weights={p.id === "custom" ? weightsBps : p.bucketsBps}
                    />
                    <span>{displayName}</span>
                  </button>
                );
              })}
            </div>

            <div className="mine-sec-head mine-alloc-head">
              <div className="mine-sec-title-group">
                <span className="mine-sec-title">Allocation</span>
                <button
                  type="button"
                  className="mine-inline-icon"
                  title="Drag bars or use sliders to weight ranges A–E"
                  aria-label="Allocation info"
                  onClick={() => onOpenAllocationModal()}
                >
                  <InfoCircleIcon />
                </button>
                {perRoundSol > 0 && (
                  <span className="mine-alloc-per-round-pill">
                    {trimNum(perRoundSol, 3)} SOL / r
                  </span>
                )}
              </div>
              <button
                type="button"
                className="mine-inline-icon"
                title="Fine-tune allocation"
                aria-label="Fine-tune allocation"
                onClick={() => onOpenAllocationModal()}
              >
                <SlidersHorizontal size={14} aria-hidden="true" />
              </button>
            </div>

            <MineAllocationCurve
              weightsBps={weightsBps}
              innerBps={round?.innerBps ?? 5}
              outerBps={round?.outerBps ?? 20}
              hideLabels
              activeRange={liveRange}
              focusedRange={focusedRange}
              onRebalance={onCurveRebalance}
            />

            <div
              className="mine-bucket-strip"
              role="group"
              aria-label="Range buckets"
            >
              {RANGE_LABELS.map((code, i) => {
                const pctNum = (weightsBps[i] ?? 0) / 100;
                const bucketSol = (perRoundSol * pctNum) / 100;
                const isFocused = focusedRange === i;
                const isLive = liveRange === i;
                return (
                  <button
                    key={code}
                    type="button"
                    className={`mine-bucket-cell${selectedBucket === i ? " is-selected" : ""}${isLive ? " is-live-range" : ""}${isFocused ? " is-focused-range" : ""}`}
                    onMouseEnter={() => setHoveredRange(i)}
                    onMouseLeave={() => setHoveredRange(null)}
                    onFocus={() => setHoveredRange(i)}
                    onBlur={() => setHoveredRange(null)}
                    onClick={() => onOpenAllocationModal(i)}
                    title={`${code} ${RANGE_NAMES[i]} — click to adjust`}
                  >
                    <span className="mine-bucket-code">
                      {code}
                      {isLive && (
                        <i className="mine-bar-live-dot" aria-hidden="true" />
                      )}
                    </span>
                    <strong className="mine-bucket-pct">
                      {pctNum.toFixed(0)}%
                    </strong>
                    <small className="mine-bucket-sol">
                      {trimNum(bucketSol, 3)}
                      <img
                        src="/wen/sol-icon.svg"
                        alt=""
                        width={10}
                        height={10}
                        aria-hidden="true"
                      />
                    </small>
                  </button>
                );
              })}
            </div>

            <div className="mine-rounds-row">
              <span className="mine-sec-title">Rounds</span>
              <div
                className="mine-rounds-chips"
                role="group"
                aria-label="Round count"
              >
                {[1, 2, 6, 12].map((n) => (
                  <button
                    key={n}
                    type="button"
                    className="mine-chip"
                    aria-pressed={safeRounds === n}
                    onClick={() => onQuickRounds(n)}
                  >
                    {n}r
                  </button>
                ))}
                <button
                  type="button"
                  className="mine-chip mine-edit-sched-chip"
                  onClick={onOpenScheduleGrid}
                >
                  <Clock3 size={11} aria-hidden="true" />
                  <span>Edit</span>
                </button>
              </div>
            </div>

            <div
              className="mine-start-row"
              role="group"
              aria-label="Target start round"
            >
              <div className="mine-start-left">
                <span className="mine-muted-note">Start</span>
                {(
                  [
                    ["now", "Now"],
                    ["next", "Next"],
                    ["plus2", "+2"],
                  ] as const
                ).map(([k, lbl]) => (
                  <button
                    key={k}
                    type="button"
                    className="mine-chip"
                    aria-pressed={startMode === k}
                    onClick={() => onStartModeChange(k)}
                  >
                    {lbl}
                  </button>
                ))}
              </div>
              <span className="mine-start-clock">{formatHm(schedStartMs)}</span>
            </div>

            <div className="mine-sched-bar">
              <strong>
                {safeRounds} {safeRounds === 1 ? "round" : "rounds"}
              </strong>
              <span>
                {formatHm(schedStartMs)} → {formatHm(schedEndMs)}
                {tz ? ` ${tz}` : ""}
              </span>
            </div>

            <div className="mine-deposit-sec">
              <div className="mine-deposit-head">
                <label htmlFor="mine-amount-input">Deposit</label>
                <button
                  type="button"
                  className="mine-bal-btn"
                  disabled={walletSolBalance <= 0}
                  onClick={() => {
                    if (walletSolBalance > 0.01) {
                      onAmountChange(
                        trimNum(Math.max(0.01, walletSolBalance - 0.005), 3),
                      );
                    }
                  }}
                >
                  Bal {trimNum(walletSolBalance, 2)} SOL
                </button>
              </div>

              <div className="mine-amount-box">
                <input
                  id="mine-amount-input"
                  className="mine-amount-input"
                  inputMode="decimal"
                  value={amountStr}
                  onChange={(e) => onAmountChange(e.target.value)}
                />
                <span className="mine-amount-unit">
                  <img
                    src="/wen/sol-icon.svg"
                    alt=""
                    width={16}
                    height={16}
                    aria-hidden="true"
                  />
                  <span>SOL</span>
                </span>
              </div>

              <div className="mine-quick-grid">
                <button
                  type="button"
                  className="mine-chip"
                  aria-pressed={amountStr === "0.1"}
                  onClick={() => onAmountChange("0.1")}
                >
                  0.1
                </button>
                <button
                  type="button"
                  className="mine-chip"
                  aria-pressed={amountStr === "0.2"}
                  onClick={() => onAmountChange("0.2")}
                >
                  0.2
                </button>
                <button
                  type="button"
                  className="mine-chip"
                  disabled={walletSolBalance <= 0}
                  onClick={() =>
                    onAmountChange(trimNum(walletSolBalance * 0.25, 3))
                  }
                >
                  25%
                </button>
                <button
                  type="button"
                  className="mine-chip"
                  disabled={walletSolBalance <= 0}
                  onClick={() =>
                    onAmountChange(trimNum(walletSolBalance * 0.5, 3))
                  }
                >
                  50%
                </button>
              </div>

              {safeRounds > 1 && parsedTotal > 0 && (
                <div className="mine-split-line">
                  {safeRounds}r × {trimNum(perRoundSol, 3)} SOL
                </div>
              )}

              {hasSkipRisk && (
                <div className="mine-skip-warn" role="status">
                  <span>
                    Min {trimNum(minTotalForRounds, 3)} SOL to avoid skipping
                    rounds
                  </span>
                  <div className="mine-skip-warn-actions">
                    <button
                      type="button"
                      className="mine-skip-fix-btn"
                      onClick={() =>
                        onAmountChange(trimNum(minTotalForRounds, 3))
                      }
                    >
                      {trimNum(minTotalForRounds, 3)} SOL
                    </button>
                    {fullUpfrontSol > minTotalForRounds + 0.001 && (
                      <button
                        type="button"
                        className="mine-skip-fix-btn"
                        onClick={() =>
                          onAmountChange(trimNum(fullUpfrontSol, 3))
                        }
                      >
                        Full {trimNum(fullUpfrontSol, 3)} SOL ({safeRounds}r)
                      </button>
                    )}
                  </div>
                </div>
              )}

              {fundingInsufficient && (
                <p className="mine-error" role="alert">
                  Need +{trimNum(shortfallSol, 3)} SOL in your Mining wallet
                </p>
              )}

              {mainnetLocked && (
                <div className="mine-gate-note" role="status">
                  {mainnetGateNote || "Mainnet mining is not enabled yet."}
                </div>
              )}
            </div>

            {notice && (
              <p className="mine-notice" role="status">
                {notice}
              </p>
            )}
            {error && (
              <p className="mine-error" role="alert">
                {error}
              </p>
            )}
          </div>

          <div className="mine-composer-foot">
            <div className="mine-foot-meta">
              <span className="mine-win-preview">
                <b style={{ color: RANGE_TEXT[previewIdx] }}>
                  {RANGE_LABELS[previewIdx]}
                </b>
                <span>{(previewWeightBps / 100).toFixed(0)}%</span>
                {previewMult > 0 && (
                  <span>
                    ·{" "}
                    {previewMult >= 10
                      ? `${previewMult.toFixed(0)}×`
                      : `${previewMult.toFixed(1)}×`}
                  </span>
                )}
                <span>
                  · Pool {trimNum(poolSol, 1)} SOL
                  {estSat > 0
                    ? ` · ~${formatCompactNum(estSat, 1)} WENSAT`
                    : ""}
                </span>
              </span>
              <strong>Entry · {formatCountdown(countdownSec)}</strong>
            </div>
            {poolSol < POOL_GATE_SOL && (
              <div className="mine-gate-bar" aria-hidden="true">
                <i style={{ width: `${poolGatePct.toFixed(1)}%` }} />
              </div>
            )}
            <button
              type="button"
              className="wt-btn-rose mine-cta-btn"
              disabled={
                busy || mainnetLocked || parsedTotal <= 0 || fundingInsufficient
              }
              onClick={onPrimarySubmit}
            >
              {mainnetLocked
                ? "Mainnet Gated"
                : fundingInsufficient
                  ? "Insufficient SOL"
                  : safeRounds > 1
                    ? `Mine · ${safeRounds}r · ${trimNum(parsedTotal, 3)} SOL →`
                    : `Mine · ${trimNum(parsedTotal, 3)} SOL →`}
            </button>
          </div>
        </>
      )}

      {composerTab === "claim" && (
        <div className="mine-composer-body mine-composer-sub">
          <MineClaimsPanel
            portfolio={portfolio}
            staking={staking}
            currentSlot={round?.roundSlot ?? 0}
            selectedWalletId={selectedWalletId}
            busy={busy}
            compact
            onClaimAsset={onClaimAsset}
            onClaimAll={onClaimAll}
            onClaimStakingBtc={onClaimStakingBtc}
            onCloseNonce={onCloseNonce}
          />
        </div>
      )}

      {composerTab === "swap" && (
        <div className="mine-composer-body mine-composer-sub">
          <div className="mine-swap-balances">
            <div className="mine-swap-bal-cell">
              <span>SOL</span>
              <b>{trimNum(portfolio?.solBalanceSol ?? 0, 4)}</b>
            </div>
            <div className="mine-swap-bal-cell">
              <span>WENSAT</span>
              <b>{formatCompactNum(portfolio?.satBalance ?? 0, 1)}</b>
            </div>
            <div className="mine-swap-bal-cell">
              <span>Price</span>
              <b>
                {lpSpotSolPerSat > 0
                  ? `${lpSpotSolPerSat.toFixed(6)} SOL`
                  : "—"}
              </b>
            </div>
            <div className="mine-swap-bal-cell">
              <span>Pool TVL</span>
              <b>
                {lpTvlSol > 0
                  ? `${formatCompactNum(lpTvlSol, 1)} SOL`
                  : poolSol > 0
                    ? `${trimNum(poolSol, 1)} SOL`
                    : "—"}
              </b>
            </div>
          </div>

          {(mintAddress || poolAddress) && (
            <dl className="mine-swap-proof">
              {mintAddress && (
                <div>
                  <dt>WENSAT Mint</dt>
                  <dd className="mine-lp-row">
                    <code title={mintAddress}>{shortAddr(mintAddress)}</code>
                    <button
                      type="button"
                      className="icon-btn"
                      aria-label="Copy WENSAT mint"
                      title="Copy WENSAT mint"
                      onClick={() =>
                        triggerCopy("mint", "WENSAT mint", mintAddress)
                      }
                    >
                      {copiedKey === "mint" ? (
                        <Check size={12} aria-hidden="true" />
                      ) : (
                        <Copy size={12} aria-hidden="true" />
                      )}
                    </button>
                    <a
                      className="icon-btn"
                      href={`https://solscan.io/token/${encodeURIComponent(mintAddress)}${solscanCluster}`}
                      target="_blank"
                      rel="noreferrer"
                      aria-label="View mint on Solscan"
                      title="Solscan"
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                    </a>
                  </dd>
                </div>
              )}
              {poolAddress && (
                <div>
                  <dt>LP Pool</dt>
                  <dd className="mine-lp-row">
                    <code title={poolAddress}>{shortAddr(poolAddress)}</code>
                    <button
                      type="button"
                      className="icon-btn"
                      aria-label="Copy LP pool"
                      title="Copy LP pool"
                      onClick={() =>
                        triggerCopy("pool", "LP pool", poolAddress)
                      }
                    >
                      {copiedKey === "pool" ? (
                        <Check size={12} aria-hidden="true" />
                      ) : (
                        <Copy size={12} aria-hidden="true" />
                      )}
                    </button>
                    <a
                      className="icon-btn"
                      href={`https://solscan.io/account/${encodeURIComponent(poolAddress)}${solscanCluster}`}
                      target="_blank"
                      rel="noreferrer"
                      aria-label="View LP pool on Solscan"
                      title="Solscan"
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                    </a>
                  </dd>
                </div>
              )}
            </dl>
          )}

          <div className="mine-swap-actions-grid">
            <button
              type="button"
              className="wt-btn-rose mine-cta-btn"
              onClick={onOpenJupiter}
            >
              Jupiter ↗
            </button>
            <a
              className="wt-btn-soft mine-cta-btn"
              style={{
                display: "inline-flex",
                alignItems: "center",
                justifyContent: "center",
                textDecoration: "none",
              }}
              href={raydiumUrl}
              target="_blank"
              rel="noreferrer"
            >
              LP Swap ↗
            </a>
          </div>
        </div>
      )}
    </aside>
  );
}
