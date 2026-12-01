import { useEffect, useRef, useState } from "react";

export type SoundMode = "all" | "important" | "muted";
export type TradingSoundKind =
  "fill" | "live" | "closing" | "win" | "sweep" | "reveal" | "error";
export type AlertCategory = "fill" | "claim" | "alert";

export interface AlertHistoryEntry {
  id: string;
  at: number;
  category: AlertCategory;
  tone: "success" | "warn" | "error" | "info";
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

/**
 * Intercepts native browser `title` attributes inside `.mine-shell` (walking `Element`
 * so SVG icon children resolve cleanly) and renders a single Muted Pro themed glass tooltip.
 */
export function ThemedTooltipLayer() {
  const [tip, setTip] = useState<TipState | null>(null);
  const activeElRef = useRef<Element | null>(null);
  const tipTextRef = useRef<string>("");
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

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
        el.setAttribute("data-wrx-tip", nativeTitle.trim());
        el.removeAttribute("title");
        return nativeTitle.trim();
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
      className={`wrx-tip is-${tip.place}`}
      role="tooltip"
      style={{ left: tip.x, top: tip.y }}
    >
      {tip.text}
    </div>
  );
}
