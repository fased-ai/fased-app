export type SoundMode = "all" | "important" | "muted";
export type TradingSoundKind =
  "fill" | "live" | "closing" | "win" | "sweep" | "reveal" | "error";
export type AlertCategory = "fill" | "claim" | "alert";
export type ActionIconKind =
  | "commit"
  | "reveal"
  | "claim"
  | "session-start"
  | "session-deposit"
  | "session-stop"
  | "session-close"
  | "stake"
  | "unstake"
  | "scheduled"
  | "ok"
  | "fail"
  | "alert";
export type ActionStatusTone =
  "ok" | "claim" | "info" | "warn" | "stop" | "fail";

export function formatAlertAge(atMs: number, nowMs = Date.now()): string {
  const sec = Math.max(0, Math.floor((nowMs - atMs) / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h`;
  return `${Math.floor(hr / 24)}d`;
}

const IMPORTANT_KINDS = new Set<TradingSoundKind>([
  "fill",
  "win",
  "closing",
  "reveal",
  "error",
]);

let sharedAudioCtx: AudioContext | null = null;
let lastPlayedAtMs = 0;
let unlockBound = false;
let masterVolumeGain = 0.7;
let executionSoundEnabled = true;
let executionSoundPreset: TradingSoundKind = "fill";

export function setTradingSoundVolume(volumePct: number): void {
  const n = Number.isFinite(volumePct) ? volumePct : 70;
  masterVolumeGain = Math.max(0, Math.min(1, n / 100));
}

export function getTradingSoundVolume(): number {
  return Math.round(masterVolumeGain * 100);
}

export function setTradingExecutionSoundPreset(preset: TradingSoundKind): void {
  executionSoundPreset = preset;
}

export function getTradingExecutionSoundPreset(): TradingSoundKind {
  return executionSoundPreset;
}

export function setTradingExecutionSoundEnabled(enabled: boolean): void {
  executionSoundEnabled = Boolean(enabled);
}

export function isTradingExecutionSoundEnabled(): boolean {
  return executionSoundEnabled;
}

export function resolveNotificationSoundKind(opts: {
  sound?: TradingSoundKind;
  source?: string;
  category?: string;
}): TradingSoundKind | null {
  if (!opts.sound) return null;
  if (opts.source === "trade" && opts.sound === "fill") {
    if (!executionSoundEnabled) return null;
    return executionSoundPreset;
  }
  return opts.sound;
}

function bindAudioGestureUnlock(): void {
  if (unlockBound || typeof window === "undefined") return;
  unlockBound = true;
  const unlock = () => {
    const ctx = getAudioContext();
    if (ctx && ctx.state === "running") {
      window.removeEventListener("pointerdown", unlock, true);
      window.removeEventListener("keydown", unlock, true);
    }
  };
  window.addEventListener("pointerdown", unlock, true);
  window.addEventListener("keydown", unlock, true);
}

bindAudioGestureUnlock();

function getAudioContext(): AudioContext | null {
  if (typeof window === "undefined") return null;
  const w = window as unknown as {
    AudioContext?: typeof AudioContext;
    webkitAudioContext?: typeof AudioContext;
  };
  const Ctor = w.AudioContext || w.webkitAudioContext;
  if (!Ctor) return null;
  try {
    if (!sharedAudioCtx || sharedAudioCtx.state === "closed") {
      sharedAudioCtx = new Ctor();
    }
    if (sharedAudioCtx && sharedAudioCtx.state === "suspended") {
      void sharedAudioCtx.resume().catch(() => {});
    }
    return sharedAudioCtx;
  } catch {
    return null;
  }
}

export function playTradingSound(
  kind: TradingSoundKind,
  mode: SoundMode = "all",
  {
    force = false,
    volumePct,
    isImportant = false,
  }: { force?: boolean; volumePct?: number; isImportant?: boolean } = {},
): void {
  if (!force) {
    if (mode === "muted") return;
    if (mode === "important" && !isImportant && !IMPORTANT_KINDS.has(kind)) {
      return;
    }
  }
  const effectiveVol =
    typeof volumePct === "number" && Number.isFinite(volumePct)
      ? Math.max(0, Math.min(1, volumePct / 100))
      : masterVolumeGain;
  if (!force && effectiveVol <= 0.001) return;
  const volScale = Math.max(0.05, effectiveVol / 0.7);
  const nowMs = Date.now();
  if (!force && nowMs - lastPlayedAtMs < 140) return;
  lastPlayedAtMs = nowMs;

  const ctx = getAudioContext();
  if (!ctx) return;

  const scheduleTone = (
    freq: number,
    startOffset: number,
    dur: number,
    peakGain: number,
    type: OscillatorType = "sine",
  ) => {
    try {
      const scaledGain = Math.max(0.001, Math.min(0.35, peakGain * volScale));
      const t0 = ctx.currentTime + startOffset;
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = type;
      osc.frequency.setValueAtTime(freq, t0);
      gain.gain.setValueAtTime(0.0001, t0);
      gain.gain.linearRampToValueAtTime(scaledGain, t0 + 0.012);
      gain.gain.exponentialRampToValueAtTime(0.0001, t0 + dur);
      osc.connect(gain);
      gain.connect(ctx.destination);
      osc.start(t0);
      osc.stop(t0 + dur + 0.01);
    } catch {
      // Ignore browser autoplay restrictions cleanly
    }
  };

  const playNow = () => {
    if (kind === "fill") {
      scheduleTone(659.25, 0, 0.075, 0.055, "triangle");
      scheduleTone(987.77, 0.055, 0.11, 0.06, "sine");
    } else if (kind === "live") {
      scheduleTone(523.25, 0, 0.09, 0.04, "sine");
    } else if (kind === "closing") {
      scheduleTone(783.99, 0, 0.09, 0.05, "sine");
      scheduleTone(783.99, 0.13, 0.11, 0.055, "sine");
    } else if (kind === "win") {
      scheduleTone(523.25, 0, 0.11, 0.05, "sine");
      scheduleTone(659.25, 0.08, 0.12, 0.055, "sine");
      scheduleTone(783.99, 0.16, 0.22, 0.065, "triangle");
    } else if (kind === "sweep") {
      scheduleTone(659.25, 0, 0.09, 0.045, "sine");
      scheduleTone(523.25, 0.08, 0.14, 0.045, "sine");
    } else if (kind === "reveal") {
      scheduleTone(880, 0, 0.13, 0.085, "sine");
      scheduleTone(1174.66, 0.13, 0.18, 0.09, "sine");
    } else if (kind === "error") {
      scheduleTone(260, 0, 0.11, 0.055, "triangle");
      scheduleTone(195, 0.09, 0.16, 0.055, "triangle");
    }
  };

  if (ctx.state === "suspended") {
    void ctx
      .resume()
      .then(() => playNow())
      .catch(() => {});
    return;
  }
  playNow();
}

/** Resolves a unified icon + semantic color tone for alerts history and live notifications. */
export function resolveAlertVisualMeta(item: {
  icon?: ActionIconKind;
  category?: AlertCategory | string;
  source?: string;
  tone?: "success" | "warn" | "error" | "info";
  title?: string;
}): { icon: ActionIconKind; tone: ActionStatusTone } {
  const toneMap: Record<string, ActionStatusTone> = {
    success: "ok",
    warn: "warn",
    error: "fail",
    info: "info",
  };
  const baseTone: ActionStatusTone = toneMap[item.tone ?? "info"] ?? "info";
  if (item.icon) {
    if (item.icon === "claim" && item.tone !== "success") {
      return { icon: item.icon, tone: "claim" };
    }
    if (
      (item.icon === "session-stop" || item.icon === "session-close") &&
      item.tone !== "error"
    ) {
      return { icon: item.icon, tone: "stop" };
    }
    return { icon: item.icon, tone: baseTone };
  }
  const lower = String(item.title ?? "").toLowerCase();
  if (item.tone === "error" || /fail|error|reject|expired|miss/.test(lower)) {
    return { icon: "fail", tone: "fail" };
  }
  if (item.category === "approval" || /approval|kill switch/.test(lower)) {
    return { icon: "scheduled", tone: "warn" };
  }
  if (item.category === "claim" || /claim|reward|ready to claim/.test(lower)) {
    return { icon: "claim", tone: item.tone === "success" ? "ok" : "claim" };
  }
  if (/closed/.test(lower)) return { icon: "session-close", tone: "stop" };
  if (/stop|cancel/.test(lower)) return { icon: "session-stop", tone: "stop" };
  if (/top.?up|deposit|fund/.test(lower)) {
    return { icon: "session-deposit", tone: "info" };
  }
  if (/session|started|running/.test(lower)) {
    return { icon: "session-start", tone: "ok" };
  }
  if (/reveal/.test(lower)) {
    return { icon: "reveal", tone: item.tone === "warn" ? "warn" : "info" };
  }
  if (/schedul|queue|cutoff|closing|open|pending|waiting/.test(lower)) {
    return { icon: "scheduled", tone: "warn" };
  }
  if (/unstake/.test(lower)) return { icon: "unstake", tone: "warn" };
  if (/stake/.test(lower)) return { icon: "stake", tone: "ok" };
  if (/settled|finished|complete|verified|confirmed|won/.test(lower)) {
    return { icon: "ok", tone: baseTone };
  }
  if (
    item.category === "fill" ||
    item.category === "order" ||
    /mined|commit|filled|entered|live/.test(lower)
  ) {
    return {
      icon: item.tone === "success" ? "commit" : "scheduled",
      tone: baseTone,
    };
  }
  return { icon: "alert", tone: baseTone };
}

/**
 * Subtle geometric 12x12 pro-terminal status & action indicators (zero checkmarks, zero clip-art).
 */
export function ActionGlyph({
  kind,
  tone = "info",
  size = 12,
}: {
  kind: ActionIconKind;
  tone?: ActionStatusTone;
  size?: number;
}) {
  return (
    <span className={`wrx-act-ico f-act-ico is-${tone}`} aria-hidden="true">
      <svg
        viewBox="0 0 12 12"
        width={size}
        height={size}
        fill="none"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        {kind === "ok" && (
          <circle cx="6" cy="6" r="2.4" fill="currentColor" stroke="none" />
        )}
        {kind === "commit" && (
          <path
            d="M6 2.6L9.4 6L6 9.4L2.6 6Z"
            fill="currentColor"
            stroke="none"
          />
        )}
        {kind === "reveal" && <path d="M6 2.4L9.6 6L6 9.6L2.4 6Z" />}
        {kind === "claim" && <path d="M8.8 3.2L3.5 8.5M3.5 4.9v3.6h3.6" />}
        {kind === "session-start" && (
          <>
            <circle cx="6" cy="6" r="4.6" strokeWidth="1.05" opacity="0.36" />
            <circle cx="6" cy="6" r="2.1" fill="currentColor" stroke="none" />
          </>
        )}
        {kind === "session-deposit" && <path d="M6 2.9v6.2M2.9 6h6.2" />}
        {kind === "session-stop" && (
          <rect x="3.5" y="3.5" width="5" height="5" rx="0.8" />
        )}
        {kind === "session-close" && <path d="M3.1 6h5.8" strokeWidth="1.45" />}
        {kind === "stake" && <path d="M6 9.1V2.9M3.6 5.3L6 2.9l2.4 2.4" />}
        {kind === "unstake" && <path d="M6 2.9v6.2M3.6 6.7L6 9.1l2.4-2.4" />}
        {kind === "scheduled" && (
          <circle cx="6" cy="6" r="3.5" strokeDasharray="2.1 2.1" />
        )}
        {kind === "fail" && (
          <path d="M3.7 3.7l4.6 4.6M8.3 3.7L3.7 8.3" strokeWidth="1.4" />
        )}
        {kind === "alert" && <circle cx="6" cy="6" r="2.2" />}
      </svg>
    </span>
  );
}
