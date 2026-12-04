import { useEffect, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";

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

export interface AlertHistoryEntry {
  id: string;
  at: number;
  category: AlertCategory;
  tone: "success" | "warn" | "error" | "info";
  icon?: ActionIconKind;
  title: string;
  detail?: string;
  txSig?: string | null;
  roundSlot?: string | null;
  read: boolean;
}

const ALERT_STORAGE_PREFIX = "wen-alerts-history-v1:";
const ALERT_MAX_ITEMS = 40;
const ALERT_TTL_MS = 7 * 24 * 60 * 60 * 1000;

function alertOwnerKey(owner: string | null | undefined): string {
  const clean = typeof owner === "string" ? owner.trim() : "";
  return /^[A-Za-z0-9_-]{3,64}$/.test(clean) ? clean : "default";
}

export function loadAlertHistory(
  owner: string | null | undefined,
): AlertHistoryEntry[] {
  try {
    if (typeof localStorage === "undefined") return [];
    const raw = localStorage.getItem(
      ALERT_STORAGE_PREFIX + alertOwnerKey(owner),
    );
    if (!raw || raw.length > 65_536) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const cutoff = Date.now() - ALERT_TTL_MS;
    return parsed
      .filter(
        (x: unknown): x is Record<string, unknown> =>
          Boolean(x) &&
          typeof x === "object" &&
          typeof (x as Record<string, unknown>).id === "string" &&
          typeof (x as Record<string, unknown>).title === "string" &&
          typeof (x as Record<string, unknown>).at === "number" &&
          ((x as Record<string, unknown>).at as number) >= cutoff,
      )
      .slice(0, ALERT_MAX_ITEMS)
      .map((x) => ({
        id: String(x.id),
        at: Number(x.at),
        category:
          x.category === "fill" || x.category === "claim"
            ? x.category
            : "alert",
        tone:
          x.tone === "success" || x.tone === "warn" || x.tone === "error"
            ? x.tone
            : "info",
        icon:
          typeof x.icon === "string" ? (x.icon as ActionIconKind) : undefined,
        title: String(x.title).slice(0, 140),
        detail:
          typeof x.detail === "string" ? x.detail.slice(0, 180) : undefined,
        txSig: typeof x.txSig === "string" ? x.txSig : null,
        roundSlot: typeof x.roundSlot === "string" ? x.roundSlot : null,
        read: Boolean(x.read),
      }));
  } catch {
    return [];
  }
}

export function saveAlertHistory(
  owner: string | null | undefined,
  items: readonly AlertHistoryEntry[],
): void {
  try {
    if (typeof localStorage === "undefined") return;
    const cutoff = Date.now() - ALERT_TTL_MS;
    const pruned = items
      .filter((x) => x.at >= cutoff)
      .slice(0, ALERT_MAX_ITEMS);
    localStorage.setItem(
      ALERT_STORAGE_PREFIX + alertOwnerKey(owner),
      JSON.stringify(pruned),
    );
  } catch {
    // Ignore storage quota or private mode
  }
}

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
  "win",
  "closing",
  "reveal",
  "error",
]);

let sharedAudioCtx: AudioContext | null = null;
let lastPlayedAtMs = 0;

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
  { force = false } = {},
): void {
  if (!force) {
    if (mode === "muted") return;
    if (mode === "important" && !IMPORTANT_KINDS.has(kind)) return;
  }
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
      const t0 = ctx.currentTime + startOffset;
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = type;
      osc.frequency.setValueAtTime(freq, t0);
      gain.gain.setValueAtTime(0.0001, t0);
      gain.gain.linearRampToValueAtTime(peakGain, t0 + 0.012);
      gain.gain.exponentialRampToValueAtTime(0.0001, t0 + dur);
      osc.connect(gain);
      gain.connect(ctx.destination);
      osc.start(t0);
      osc.stop(t0 + dur + 0.01);
    } catch {
      // Ignore browser autoplay restrictions cleanly
    }
  };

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
}

interface TipState {
  text: string;
  x: number;
  y: number;
  place: "top" | "bottom";
}

const NAMED_ARIA_TAGS = new Set([
  "BUTTON",
  "A",
  "INPUT",
  "SELECT",
  "TEXTAREA",
  "SUMMARY",
  "SVG",
]);

/**
 * Intercepts native browser `title` attributes inside `.mine-shell` (walking `Element`
 * so SVG icon children resolve cleanly) and renders a single Muted Pro themed glass tooltip.
 */
export function ThemedTooltipLayer() {
  const { t } = useUI();
  const [tip, setTip] = useState<TipState | null>(null);
  const tipNodeRef = useRef<HTMLDivElement | null>(null);
  const activeElRef = useRef<Element | null>(null);
  const tipTextRef = useRef<string>("");
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    const node = tipNodeRef.current as
      | (HTMLDivElement & {
          showPopover?: () => void;
          hidePopover?: () => void;
        })
      | null;
    if (!node) return;
    if (tip) {
      try {
        node.showPopover?.();
      } catch {
        // Fallback to fixed z-index positioning if Popover API is unsupported
      }
    } else {
      try {
        node.hidePopover?.();
      } catch {
        // Ignore if already hidden
      }
    }
  }, [tip]);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const isCoarseOnly =
      typeof window !== "undefined" &&
      window.matchMedia?.("(hover: none) and (pointer: coarse)").matches;
    if (isCoarseOnly) return;

    const clearTimer = () => {
      if (timerRef.current !== null) {
        clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };

    const hide = () => {
      clearTimer();
      activeElRef.current = null;
      tipTextRef.current = "";
      setTip(null);
    };

    const promoteTitle = (el: Element): string => {
      const nativeTitle = el.getAttribute("title");
      if (nativeTitle && nativeTitle.trim()) {
        const clean = nativeTitle.trim();
        el.setAttribute("data-wrx-tip", clean);
        const role = el.getAttribute("role");
        const canReceiveAriaLabel =
          NAMED_ARIA_TAGS.has(el.tagName.toUpperCase()) ||
          (!!role &&
            role !== "presentation" &&
            role !== "none" &&
            role !== "generic");
        if (
          canReceiveAriaLabel &&
          !el.hasAttribute("aria-label") &&
          !el.hasAttribute("aria-labelledby") &&
          !(el.textContent && el.textContent.trim())
        ) {
          el.setAttribute("aria-label", clean);
        }
        el.removeAttribute("title");
        return clean;
      }
      return el.getAttribute("data-wrx-tip")?.trim() ?? "";
    };

    const findTipHost = (
      start: EventTarget | null,
    ): { el: Element; text: string } | null => {
      let cur: Element | null = start instanceof Element ? start : null;
      if (!cur || !cur.closest(".mine-shell")) return null;
      while (cur && cur !== document.body && cur !== document.documentElement) {
        if (cur.hasAttribute("title") || cur.hasAttribute("data-wrx-tip")) {
          const text = promoteTitle(cur);
          if (text) return { el: cur, text };
        }
        cur = cur.parentElement;
      }
      return null;
    };

    const computePos = (el: Element, text: string): TipState => {
      const rect = el.getBoundingClientRect();
      const vw = window.innerWidth || 1280;
      const estW = Math.min(280, Math.max(80, text.length * 6.6 + 22));
      const rawCenter = rect.left + rect.width / 2;
      const x = Math.max(
        estW / 2 + 10,
        Math.min(vw - estW / 2 - 10, rawCenter),
      );
      const preferTop = rect.top > 56;
      return {
        text,
        x: Math.round(x),
        y: Math.round(preferTop ? rect.top - 8 : rect.bottom + 8),
        place: preferTop ? "top" : "bottom",
      };
    };

    const showFor = (target: EventTarget | null, delayMs: number) => {
      const hit = findTipHost(target);
      if (!hit) {
        hide();
        return;
      }
      if (activeElRef.current === hit.el && tipTextRef.current === hit.text) {
        return;
      }
      clearTimer();
      activeElRef.current = hit.el;
      timerRef.current = setTimeout(() => {
        if (activeElRef.current !== hit.el || !hit.el.isConnected) return;
        const freshText = promoteTitle(hit.el) || hit.text;
        tipTextRef.current = freshText;
        setTip(computePos(hit.el, freshText));
      }, delayMs);
    };

    const onOver = (e: MouseEvent) => showFor(e.target, 120);
    const onOut = (e: MouseEvent) => {
      const el = activeElRef.current;
      if (!el) return;
      const next = e.relatedTarget as Node | null;
      if (next && el.contains(next)) return;
      hide();
    };
    const onFocusIn = (e: FocusEvent) => {
      if ((e.target as HTMLElement | null)?.matches?.(":focus-visible")) {
        showFor(e.target, 160);
      }
    };
    const onScrollOrDown = () => hide();
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") hide();
    };

    document.addEventListener("mouseover", onOver, true);
    document.addEventListener("mouseout", onOut, true);
    document.addEventListener("focusin", onFocusIn, true);
    document.addEventListener("focusout", hide, true);
    document.addEventListener("pointerdown", onScrollOrDown, true);
    window.addEventListener("scroll", onScrollOrDown, true);
    window.addEventListener("resize", onScrollOrDown);
    window.addEventListener("keydown", onKeyDown);

    return () => {
      clearTimer();
      document.removeEventListener("mouseover", onOver, true);
      document.removeEventListener("mouseout", onOut, true);
      document.removeEventListener("focusin", onFocusIn, true);
      document.removeEventListener("focusout", hide, true);
      document.removeEventListener("pointerdown", onScrollOrDown, true);
      window.removeEventListener("scroll", onScrollOrDown, true);
      window.removeEventListener("resize", onScrollOrDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, []);

  if (!tip) return null;
  return (
    <div
      ref={tipNodeRef}
      popover="manual"
      className={`wrx-tip is-${tip.place}`}
      role="tooltip"
      style={{ left: tip.x, top: tip.y }}
    >
      {t(tip.text)}
    </div>
  );
}

/** Resolves a unified icon + semantic color tone for any WEN mining operation. */
export function resolveOperationMeta(operation: string | null | undefined): {
  icon: ActionIconKind;
  tone: ActionStatusTone;
} {
  const op = String(operation ?? "").toLowerCase();
  if (!op) return { icon: "alert", tone: "info" };
  if (op.includes("commit") || op === "mine") {
    return { icon: "commit", tone: "ok" };
  }
  if (op.includes("reveal")) return { icon: "reveal", tone: "info" };
  if (op.includes("claim") || op.includes("payout")) {
    return { icon: "claim", tone: "ok" };
  }
  if (op.includes("session") && (op.includes("start") || op.includes("open"))) {
    return { icon: "session-start", tone: "ok" };
  }
  if (
    op.includes("session") &&
    (op.includes("deposit") || op.includes("topup") || op.includes("top_up"))
  ) {
    return { icon: "session-deposit", tone: "info" };
  }
  if (op.includes("session") && op.includes("stop")) {
    return { icon: "session-stop", tone: "stop" };
  }
  if (op.includes("session") && op.includes("close")) {
    return { icon: "session-close", tone: "stop" };
  }
  if (op.includes("unstake")) return { icon: "unstake", tone: "warn" };
  if (op.includes("stake")) return { icon: "stake", tone: "info" };
  return { icon: "alert", tone: "info" };
}

/** Resolves a unified icon + semantic color tone for transaction/entry status. */
export function resolveTxStatusMeta(
  status?: string | null,
  stage?: string | null,
  failed?: boolean,
): { icon: ActionIconKind; tone: ActionStatusTone } {
  if (failed) return { icon: "fail", tone: "fail" };
  const s = String(status ?? "").toUpperCase();
  if (
    s === "VERIFIED_SUCCESS" ||
    s === "CONFIRMED" ||
    s === "FINALIZED" ||
    s === "SETTLED" ||
    s === "CLAIMED" ||
    s === "SUBMITTED"
  ) {
    return { icon: "ok", tone: "ok" };
  }
  if (
    s === "VERIFIED_FAILURE" ||
    s === "VERIFIED_NOT_INCLUDED" ||
    s === "EXPIRED_UNBOUND_INTENT" ||
    s === "FAILED" ||
    s === "ERROR" ||
    s === "REJECTED"
  ) {
    return { icon: "fail", tone: "fail" };
  }
  if (stage) return { icon: "scheduled", tone: "warn" };
  if (s === "OBSERVED" || s === "REVEALED") {
    return { icon: "ok", tone: "info" };
  }
  return { icon: "scheduled", tone: "warn" };
}

/** Resolves a unified icon + semantic color tone for multi-round session lifecycle state. */
export function resolveSessionStateMeta(state: string | null | undefined): {
  icon: ActionIconKind;
  tone: ActionStatusTone;
} {
  const s = String(state ?? "").toUpperCase();
  if (s === "ACTIVE" || s === "RUNNING") {
    return { icon: "session-start", tone: "ok" };
  }
  if (s === "STOPPING" || s === "PAUSED") {
    return { icon: "scheduled", tone: "warn" };
  }
  if (s === "STOPPED") return { icon: "session-stop", tone: "stop" };
  if (s === "PENDING" || s === "PENDING_FUNDING") {
    return { icon: "scheduled", tone: "warn" };
  }
  if (s === "CLOSED" || s === "COMPLETED") {
    return { icon: "session-close", tone: "stop" };
  }
  return { icon: "scheduled", tone: "info" };
}

/** Resolves a unified icon + semantic color tone for alerts history and live toasts. */
export function resolveAlertVisualMeta(item: {
  icon?: ActionIconKind;
  category?: AlertCategory;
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
    <span className={`wrx-act-ico is-${tone}`} aria-hidden="true">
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
