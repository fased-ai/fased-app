import { memo, useEffect, useState } from "react";
import { useUI } from "../../ui-preferences";
import type { RoundTelemetry } from "../../wen-mining";

export function formatBarCountdown(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) {
    return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
  }
  return `${String(m).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
}

export function formatRoundPhaseLabel(phase?: string | null): string {
  switch ((phase ?? "").toUpperCase()) {
    case "COMMIT":
      return "Entry";
    case "REVEAL":
      return "Reveal";
    case "LOCKED":
    case "OBSERVE":
      return "Observe";
    case "SETTLING":
      return "Settling";
    case "SETTLED":
      return "Claim";
    default:
      return "Entry";
  }
}

/**
 * Matches WEN Lean V1 round window cutoffs (start - 60s commit close, start - 30s reveal close):
 * - remainingSec > 60: Entry window counting down to commit close (remainingSec - 60)
 * - 30 < remainingSec <= 60: Reveal window counting down to reveal close (remainingSec - 30)
 * - remainingSec <= 30: Observe / settlement observation window counting down to round start
 */
export function roundEntryHint(
  phase: string,
  remainingSec: number,
  slot: number,
) {
  return phase === "COMMIT" && remainingSec > 60
    ? `Entry open for #${slot}`
    : `Entry closed for #${slot}`;
}

export function resolveRoundPhaseCountdown(
  phase?: string | null,
  remainingSec = 0,
): { phase: string; label: string; phaseSec: number } {
  const raw = (phase ?? "COMMIT").toUpperCase();
  const rem = Math.max(0, Math.floor(remainingSec));
  if (raw === "SETTLED" || raw === "SETTLING" || raw === "OBSERVE") {
    return { phase: raw, label: formatRoundPhaseLabel(raw), phaseSec: rem };
  }
  if (rem > 60) {
    return { phase: "COMMIT", label: "Entry", phaseSec: rem - 60 };
  }
  if (rem > 30) {
    return { phase: "REVEAL", label: "Reveal", phaseSec: rem - 30 };
  }
  return { phase: "OBSERVE", label: "Observe", phaseSec: rem };
}

export interface RoundPhaseStage {
  stage: "commit" | "commit_lead" | "reveal" | "observe" | "rolling";
  phase: string;
  label: string;
  pastCommitCutoff: boolean;
  withinCommitLead30s: boolean;
  withinClosing60s: boolean;
  isRolling: boolean;
}

export function resolveEffectiveEndsAtSec(
  endsAt?: number | null,
  remainingSec?: number | null,
  syncedAtMs?: number,
): number {
  if (typeof endsAt === "number" && Number.isFinite(endsAt) && endsAt > 0) {
    return endsAt;
  }
  if (
    typeof remainingSec === "number" &&
    Number.isFinite(remainingSec) &&
    remainingSec > 0
  ) {
    return (syncedAtMs ?? Date.now()) / 1000 + remainingSec;
  }
  return 0;
}

export function computeRemainingSec(
  endsAtSec: number,
  nowMs = Date.now(),
): number {
  if (!Number.isFinite(endsAtSec) || endsAtSec <= 0) return 0;
  return Math.max(0, Math.floor(endsAtSec - nowMs / 1000));
}

// Apply the 30-second scheduling lead only to a session, never to a direct entry.
export function entryBaseSlot(
  slot: number,
  stage: Pick<RoundPhaseStage, "pastCommitCutoff" | "withinCommitLead30s">,
  session: boolean,
) {
  return slot > 0
    ? slot +
        Number(stage.pastCommitCutoff || (session && stage.withinCommitLead30s))
    : 0;
}

export function resolveRoundPhaseStage(
  rawPhase: string | null | undefined,
  remainingSec: number,
): RoundPhaseStage {
  const rem = Math.max(0, Math.floor(remainingSec));
  const { phase, label, phaseSec } = resolveRoundPhaseCountdown(rawPhase, rem);
  const pastCommitCutoff = phase !== "COMMIT";
  const withinCommitLead30s = phase === "COMMIT" && phaseSec <= 30;
  const withinClosing60s = rem > 4 && rem <= 60;
  const isRolling = rem <= 0;
  const stage: RoundPhaseStage["stage"] = isRolling
    ? "rolling"
    : phase === "COMMIT"
      ? withinCommitLead30s
        ? "commit_lead"
        : "commit"
      : phase === "REVEAL"
        ? "reveal"
        : "observe";
  return {
    stage,
    phase,
    label,
    pastCommitCutoff,
    withinCommitLead30s,
    withinClosing60s,
    isRolling,
  };
}

/**
 * Returns milliseconds until `computeRemainingSec(endsAtSec, t)` crosses the next
 * discrete phase threshold in [90, 60, 30, 0], or null once the round has reached 0.
 */
export function nextRoundStageDelayMs(
  endsAtSec: number,
  nowMs = Date.now(),
): number | null {
  if (!Number.isFinite(endsAtSec) || endsAtSec <= 0) return null;
  const rem = computeRemainingSec(endsAtSec, nowMs);
  if (rem <= 0) return null;
  const nextThreshold = rem > 90 ? 90 : rem > 60 ? 60 : rem > 30 ? 30 : 0;
  // floor(endsAtSec - t) <= nextThreshold iff endsAtSec - t < nextThreshold + 1
  const crossAtMs = (endsAtSec - (nextThreshold + 1)) * 1000;
  return Math.max(20, Math.ceil(crossAtMs - nowMs) + 25);
}

/**
 * Leaf-only 1 Hz countdown clock. Pauses automatically when the tab is hidden
 * and resyncs immediately on visibilitychange. When `overrideSec` is provided,
 * no timer is created.
 */
export function useRoundCountdownSec(
  endsAtSec: number,
  overrideSec?: number,
): number {
  const [sec, setSec] = useState<number>(() =>
    typeof overrideSec === "number"
      ? Math.max(0, Math.floor(overrideSec))
      : computeRemainingSec(endsAtSec),
  );

  useEffect(() => {
    if (typeof overrideSec === "number") {
      const next = Math.max(0, Math.floor(overrideSec));
      setSec((prev) => (prev === next ? prev : next));
      return;
    }
    const sync = () => {
      if (typeof document !== "undefined" && document.hidden) return;
      const next = computeRemainingSec(endsAtSec);
      setSec((prev) => (prev === next ? prev : next));
    };
    sync();
    if (endsAtSec <= 0) return;
    const id = window.setInterval(sync, 1_000);
    const onVis = () => {
      if (typeof document !== "undefined" && !document.hidden) sync();
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVis);
    }
    return () => {
      window.clearInterval(id);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVis);
      }
    };
  }, [endsAtSec, overrideSec]);

  return typeof overrideSec === "number"
    ? Math.max(0, Math.floor(overrideSec))
    : sec;
}

function stagesEqual(a: RoundPhaseStage, b: RoundPhaseStage): boolean {
  return (
    a.stage === b.stage &&
    a.phase === b.phase &&
    a.label === b.label &&
    a.pastCommitCutoff === b.pastCommitCutoff &&
    a.withinCommitLead30s === b.withinCommitLead30s &&
    a.withinClosing60s === b.withinClosing60s &&
    a.isRolling === b.isRolling
  );
}

/**
 * Discrete phase-stage tracker that fires at most 4 times per 10-minute round
 * (at 90s, 60s, 30s, and 0s) instead of every second.
 */
export function useRoundPhaseStage(
  rawPhase: string | null | undefined,
  endsAtSec: number,
): RoundPhaseStage {
  const [stage, setStage] = useState<RoundPhaseStage>(() =>
    resolveRoundPhaseStage(rawPhase, computeRemainingSec(endsAtSec)),
  );

  useEffect(() => {
    let cancelled = false;
    let timerId: number | undefined;

    const syncAndSchedule = () => {
      if (cancelled) return;
      const nowMs = Date.now();
      const next = resolveRoundPhaseStage(
        rawPhase,
        computeRemainingSec(endsAtSec, nowMs),
      );
      setStage((prev) => (stagesEqual(prev, next) ? prev : next));
      if (typeof document !== "undefined" && document.hidden) return;
      const delayMs = nextRoundStageDelayMs(endsAtSec, nowMs);
      if (delayMs !== null) {
        timerId = window.setTimeout(syncAndSchedule, delayMs);
      }
    };

    const onVis = () => {
      if (cancelled) return;
      if (timerId !== undefined) {
        window.clearTimeout(timerId);
        timerId = undefined;
      }
      if (typeof document === "undefined" || !document.hidden) {
        syncAndSchedule();
      }
    };

    syncAndSchedule();
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVis);
    }
    return () => {
      cancelled = true;
      if (timerId !== undefined) window.clearTimeout(timerId);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVis);
      }
    };
  }, [rawPhase, endsAtSec]);

  return stage;
}

export type RoundCountdownProps =
  | {
      mode: "composer";
      endsAtSec: number;
      rawPhase?: string | null;
      isOffline: boolean;
      isLiveRound: boolean;
      showFutureStart: boolean;
      futureStartHm: string;
      countdownSecOverride?: number;
    }
  | {
      mode: "mobile";
      endsAtSec: number;
      rawPhase?: string | null;
      isLiveRound: boolean;
      offset: number;
      startHm: string;
    };

export const RoundCountdown = memo(function RoundCountdown(
  props: RoundCountdownProps,
) {
  const { t } = useUI();
  const countdownSec = useRoundCountdownSec(
    props.endsAtSec,
    props.mode === "composer" ? props.countdownSecOverride : undefined,
  );
  const {
    phase: phaseUpper,
    label: phaseLabel,
    phaseSec: phaseCountdownSec,
  } = resolveRoundPhaseCountdown(props.rawPhase, countdownSec);

  if (props.mode === "mobile") {
    const isRevealNow = props.offset === 0 && phaseUpper === "REVEAL";
    const isRolling = props.isLiveRound && countdownSec <= 0;
    const timer =
      props.offset > 0
        ? `Start · ${props.startHm}`
        : isRolling
          ? "Rolling…"
          : isRevealNow
            ? `Reveal · ${formatBarCountdown(phaseCountdownSec)}`
            : `Cutoff · ${formatBarCountdown(phaseCountdownSec)}`;
    return <b className="mono">{timer}</b>;
  }

  const rollingNow = props.isLiveRound && phaseCountdownSec <= 0;
  return (
    <b
      title={
        !props.isOffline && !props.showFutureStart && phaseUpper === "COMMIT"
          ? "Entry cutoff closes 60s before the 10-minute BTC race opens. The chart header shows the live observing race countdown."
          : undefined
      }
    >
      {props.isOffline
        ? t("Paused")
        : props.showFutureStart
          ? `${t("Start")} · ${props.futureStartHm}`
          : rollingNow
            ? t("Rolling…")
            : `${phaseUpper === "COMMIT" ? t("Cutoff") : phaseLabel} · ${formatBarCountdown(phaseCountdownSec)}`}
    </b>
  );
});

export const MineDocumentTitle = memo(function MineDocumentTitle({
  round,
  endsAtSec,
  hasUnrevealedDirect,
}: {
  round?: RoundTelemetry | null;
  endsAtSec: number;
  hasUnrevealedDirect: boolean;
}) {
  const countdownSec = useRoundCountdownSec(endsAtSec);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const baseTitle = "Fased";
    if (!round || !round.roundSlot) {
      if (document.title !== baseTitle) document.title = baseTitle;
      return;
    }
    const { phase: livePhase, phaseSec } = resolveRoundPhaseCountdown(
      round.phase,
      countdownSec,
    );
    const isReveal = livePhase === "REVEAL";
    const showSec = isReveal ? phaseSec : countdownSec;
    const cd = formatBarCountdown(showSec);
    const liveOpen =
      typeof round.liveOracleOpenUsd === "number" && round.liveOracleOpenUsd > 0
        ? round.liveOracleOpenUsd
        : round.openPriceUsd;
    const mv =
      liveOpen > 0 && round.markPriceUsd > 0
        ? ((round.markPriceUsd - liveOpen) / liveOpen) * 10_000
        : (round.moveBps ?? 0);
    const inBps = round.liveRaceInnerBps || round.innerBps || 5;
    const outBps = round.liveRaceOuterBps || round.outerBps || 20;
    const rIdx =
      mv < -outBps ? 0 : mv < -inBps ? 1 : mv < inBps ? 2 : mv < outBps ? 3 : 4;
    const rangeLetter = String.fromCharCode(65 + rIdx);
    const next =
      isReveal && hasUnrevealedDirect
        ? `[${cd} REVEAL] Fased`
        : `${cd} · ${rangeLetter} · Fased`;
    if (document.title !== next) document.title = next;
  }, [round, countdownSec, hasUnrevealedDirect]);

  useEffect(() => {
    return () => {
      if (typeof document !== "undefined") {
        document.title = "Fased";
      }
    };
  }, []);

  return null;
});
