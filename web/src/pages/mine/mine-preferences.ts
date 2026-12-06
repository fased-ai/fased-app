// Per-wallet validated display, layout, and chart indicator preferences for Fased #mine.
// Persists UI preferences only — never secrets or keys.

import type { SoundMode } from "./mine-trading-ux";

export type FontScalePref = "compact" | "default" | "large";
export type LayoutPresetPref = "default" | "flipped" | "pro";
export type CornerStylePref = "sharp" | "soft";

export interface MineDisplayPrefs {
  fontScale: FontScalePref;
  soundMode: SoundMode;
  layoutPreset: LayoutPresetPref;
  cornerStyle: CornerStylePref;
  chartHeightPx: number | null;
  showPreviewBands: boolean;
  showHitBar: boolean;
  highContrast: boolean;
}

export const DEFAULT_MINE_DISPLAY_PREFS: Readonly<MineDisplayPrefs> =
  Object.freeze({
    fontScale: "default",
    soundMode: "all",
    layoutPreset: "default",
    cornerStyle: "sharp",
    chartHeightPx: null,
    showPreviewBands: true,
    showHitBar: false,
    highContrast: false,
  });

const STORAGE_PREFIX = "fased:mine:display-prefs-v1:";

const ALLOWED_FONT_SCALES: readonly FontScalePref[] = [
  "compact",
  "default",
  "large",
];
const ALLOWED_SOUND_MODES: readonly SoundMode[] = ["all", "important", "muted"];
const ALLOWED_CORNERS: readonly CornerStylePref[] = ["sharp", "soft"];

function ownerKey(owner: string | null | undefined): string {
  const clean = typeof owner === "string" ? owner.trim() : "";
  if (/^[A-Za-z0-9_-]{3,64}$/.test(clean)) return clean;
  return "default";
}

export function sanitizeMineDisplayPrefs(raw: unknown): MineDisplayPrefs {
  const src =
    raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
  const rawHeight = Number(src.chartHeightPx);
  const chartHeightPx =
    src.chartHeightPx !== null &&
    src.chartHeightPx !== undefined &&
    Number.isInteger(rawHeight) &&
    rawHeight >= 220 &&
    rawHeight <= 560
      ? rawHeight
      : null;

  return {
    fontScale: ALLOWED_FONT_SCALES.includes(src.fontScale as FontScalePref)
      ? (src.fontScale as FontScalePref)
      : DEFAULT_MINE_DISPLAY_PREFS.fontScale,
    soundMode: ALLOWED_SOUND_MODES.includes(src.soundMode as SoundMode)
      ? (src.soundMode as SoundMode)
      : DEFAULT_MINE_DISPLAY_PREFS.soundMode,
    layoutPreset:
      src.layoutPreset === "pro"
        ? "pro"
        : src.layoutPreset === "trader" || src.layoutPreset === "flipped"
          ? "flipped"
          : src.layoutPreset === "standard" ||
              src.layoutPreset === "focus" ||
              src.layoutPreset === "default"
            ? "default"
            : DEFAULT_MINE_DISPLAY_PREFS.layoutPreset,
    cornerStyle: ALLOWED_CORNERS.includes(src.cornerStyle as CornerStylePref)
      ? (src.cornerStyle as CornerStylePref)
      : DEFAULT_MINE_DISPLAY_PREFS.cornerStyle,
    chartHeightPx,
    showPreviewBands:
      typeof src.showPreviewBands === "boolean"
        ? src.showPreviewBands
        : DEFAULT_MINE_DISPLAY_PREFS.showPreviewBands,
    showHitBar:
      typeof src.showHitBar === "boolean"
        ? src.showHitBar
        : DEFAULT_MINE_DISPLAY_PREFS.showHitBar,
    highContrast:
      typeof src.highContrast === "boolean"
        ? src.highContrast
        : DEFAULT_MINE_DISPLAY_PREFS.highContrast,
  };
}

export function loadMineDisplayPrefs(
  owner: string | null | undefined,
): MineDisplayPrefs {
  try {
    if (typeof localStorage === "undefined") {
      return { ...DEFAULT_MINE_DISPLAY_PREFS };
    }
    const key = ownerKey(owner);
    const raw =
      (key !== "default" ? localStorage.getItem(STORAGE_PREFIX + key) : null) ??
      localStorage.getItem(STORAGE_PREFIX + "default");
    if (!raw || raw.length > 16_384) return { ...DEFAULT_MINE_DISPLAY_PREFS };
    return sanitizeMineDisplayPrefs(JSON.parse(raw));
  } catch {
    return { ...DEFAULT_MINE_DISPLAY_PREFS };
  }
}

export function saveMineDisplayPrefs(
  owner: string | null | undefined,
  patch: Partial<MineDisplayPrefs>,
): MineDisplayPrefs {
  const current = loadMineDisplayPrefs(owner);
  const next = sanitizeMineDisplayPrefs({ ...current, ...patch });
  try {
    if (typeof localStorage !== "undefined") {
      const serialized = JSON.stringify(next);
      const key = ownerKey(owner);
      localStorage.setItem(STORAGE_PREFIX + key, serialized);
      if (key !== "default") {
        localStorage.setItem(STORAGE_PREFIX + "default", serialized);
      }
    }
  } catch {
    // Ignore storage quota or private mode
  }
  return next;
}
