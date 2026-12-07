import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { CircleHelp, Monitor, Moon, RotateCcw, Sun } from "./icons";
import {
  ensureLanguageLoaded,
  isLanguageLoaded,
  languages,
  resolveLanguage,
  translate,
  type Language,
} from "./ui-language";

export type Theme = "system" | "light" | "dark";
export type FontScale = "compact" | "default" | "large";
export type CornerStyle = "sharp" | "soft";
export type LayoutPreset = "default" | "flipped" | "pro";
export type ShortcutScope =
  "global" | "mine" | "trade" | "news" | "tasks" | "chat";
export type ShortcutScopes = Record<ShortcutScope, boolean>;

export const SHORTCUT_SCOPES: readonly ShortcutScope[] = [
  "global",
  "mine",
  "trade",
  "news",
  "tasks",
  "chat",
];

export const defaultShortcutScopes: ShortcutScopes = {
  global: true,
  mine: true,
  trade: true,
  news: true,
  tasks: true,
  chat: true,
};

export type UIPreferences = {
  theme: Theme;
  language: Language | "system";
  rail: boolean;
  fontScale: FontScale;
  cornerStyle: CornerStyle;
  highContrast: boolean;
  layoutPreset: LayoutPreset;
  shortcuts: ShortcutScopes;
};
export const UI_PREFERENCES_KEY = "fased.ui-preferences.v1";
export const LAYOUT_RESET_EVENT = "fased:layout-reset";

export const defaultPreferences: UIPreferences = {
  theme: "system",
  language: "system",
  rail: true,
  fontScale: "default",
  cornerStyle: "sharp",
  highContrast: false,
  layoutPreset: "default",
  shortcuts: { ...defaultShortcutScopes },
};

function sanitizeShortcuts(raw: unknown): ShortcutScopes {
  const src =
    raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
  return {
    global:
      typeof src.global === "boolean"
        ? src.global
        : defaultShortcutScopes.global,
    mine: typeof src.mine === "boolean" ? src.mine : defaultShortcutScopes.mine,
    trade:
      typeof src.trade === "boolean" ? src.trade : defaultShortcutScopes.trade,
    news: typeof src.news === "boolean" ? src.news : defaultShortcutScopes.news,
    tasks:
      typeof src.tasks === "boolean" ? src.tasks : defaultShortcutScopes.tasks,
    chat: typeof src.chat === "boolean" ? src.chat : defaultShortcutScopes.chat,
  };
}

export function parsePreferences(raw: string | null): UIPreferences {
  try {
    const v = JSON.parse(raw || "null");
    if (!v || typeof v !== "object" || Array.isArray(v)) {
      return {
        ...defaultPreferences,
        shortcuts: { ...defaultShortcutScopes },
      };
    }
    return {
      theme: ["system", "light", "dark"].includes(v.theme) ? v.theme : "system",
      language:
        v.language === "system" || Object.hasOwn(languages, v.language)
          ? v.language
          : "system",
      rail: typeof v.rail === "boolean" ? v.rail : true,
      fontScale: (["compact", "default", "large"] as const).includes(
        v.fontScale,
      )
        ? v.fontScale
        : "default",
      cornerStyle: (["sharp", "soft"] as const).includes(v.cornerStyle)
        ? v.cornerStyle
        : "sharp",
      highContrast:
        typeof v.highContrast === "boolean" ? v.highContrast : false,
      layoutPreset: (["default", "flipped", "pro"] as const).includes(
        v.layoutPreset,
      )
        ? v.layoutPreset
        : "default",
      shortcuts: sanitizeShortcuts(v.shortcuts),
    };
  } catch {
    return {
      ...defaultPreferences,
      shortcuts: { ...defaultShortcutScopes },
    };
  }
}

function load(): UIPreferences {
  try {
    const raw = localStorage.getItem(UI_PREFERENCES_KEY);
    const parsed = parsePreferences(raw);
    const rawObj =
      raw && raw.startsWith("{")
        ? (JSON.parse(raw) as Record<string, unknown>)
        : null;
    if (
      !rawObj ||
      (rawObj.fontScale === undefined &&
        rawObj.cornerStyle === undefined &&
        rawObj.layoutPreset === undefined &&
        rawObj.highContrast === undefined)
    ) {
      const legacyRaw = localStorage.getItem(
        "fased:mine:display-prefs-v1:default",
      );
      if (legacyRaw) {
        const legacy = JSON.parse(legacyRaw) as Record<string, unknown>;
        if (
          (["compact", "default", "large"] as const).includes(
            legacy.fontScale as FontScale,
          )
        ) {
          parsed.fontScale = legacy.fontScale as FontScale;
        }
        if (
          (["sharp", "soft"] as const).includes(
            legacy.cornerStyle as CornerStyle,
          )
        ) {
          parsed.cornerStyle = legacy.cornerStyle as CornerStyle;
        }
        if (typeof legacy.highContrast === "boolean") {
          parsed.highContrast = legacy.highContrast;
        }
        if (
          (["default", "flipped", "pro"] as const).includes(
            legacy.layoutPreset as LayoutPreset,
          )
        ) {
          parsed.layoutPreset = legacy.layoutPreset as LayoutPreset;
        }
      }
    }
    return parsed;
  } catch {
    return {
      ...defaultPreferences,
      shortcuts: { ...defaultShortcutScopes },
    };
  }
}
function usePreferenceState() {
  const [preferences, setPreferences] = useState(load);
  const preferencesRef = useRef(preferences);
  preferencesRef.current = preferences;
  const [storageError, setStorageError] = useState(false);
  const [catalogTick, setCatalogTick] = useState(0);
  const language = resolveLanguage(preferences.language, navigator.languages);
  const [resolvedTheme, setResolvedTheme] = useState<"light" | "dark">(() =>
    preferences.theme === "light" || preferences.theme === "dark"
      ? preferences.theme
      : typeof matchMedia === "function" &&
          matchMedia("(prefers-color-scheme: light)").matches
        ? "light"
        : "dark",
  );
  useLayoutEffect(() => {
    const media = matchMedia("(prefers-color-scheme: dark)");
    const apply = () => {
      const resolved =
        preferences.theme === "system"
          ? media.matches
            ? "dark"
            : "light"
          : preferences.theme;
      setResolvedTheme(resolved);
      document.documentElement.dataset.theme = resolved;
      const meta = document.querySelector<HTMLMetaElement>(
        'meta[name="theme-color"]',
      );
      if (meta) {
        meta.content = resolved === "light" ? "#F3F4F7" : "#0A0C10";
      }
    };
    apply();
    media.addEventListener("change", apply);
    return () => media.removeEventListener("change", apply);
  }, [preferences.theme]);
  useLayoutEffect(() => {
    const ds = document.documentElement.dataset;
    ds.fontScale = preferences.fontScale;
    ds.corners = preferences.cornerStyle;
    ds.contrast = preferences.highContrast ? "high" : "standard";
    ds.layout = preferences.layoutPreset;
  }, [
    preferences.fontScale,
    preferences.cornerStyle,
    preferences.highContrast,
    preferences.layoutPreset,
  ]);
  useEffect(() => {
    document.documentElement.lang = language === "zh" ? "zh-Hans" : language;
  }, [language]);
  useEffect(() => {
    if (isLanguageLoaded(language)) return;
    let active = true;
    void ensureLanguageLoaded(language)
      .then(() => {
        if (active) setCatalogTick((n) => n + 1);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [language]);
  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === UI_PREFERENCES_KEY || e.key === null)
        setPreferences(load());
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }, []);
  const update = useCallback((patch: Partial<UIPreferences>) => {
    const next: UIPreferences = {
      ...preferencesRef.current,
      ...patch,
      shortcuts: patch.shortcuts
        ? sanitizeShortcuts({
            ...preferencesRef.current.shortcuts,
            ...patch.shortcuts,
          })
        : preferencesRef.current.shortcuts,
    };
    preferencesRef.current = next;
    setPreferences(next);
    try {
      localStorage.setItem(UI_PREFERENCES_KEY, JSON.stringify(next));
      setStorageError(false);
    } catch {
      setStorageError(true);
    }
    if (patch.language !== undefined) {
      const nextLanguage = resolveLanguage(next.language, navigator.languages);
      if (!isLanguageLoaded(nextLanguage)) {
        void ensureLanguageLoaded(nextLanguage)
          .then(() => {
            setCatalogTick((n) => n + 1);
          })
          .catch(() => {});
      }
    }
  }, []);
  const resetDisplayLayout = useCallback(() => {
    update({
      fontScale: "default",
      cornerStyle: "sharp",
      highContrast: false,
      layoutPreset: "default",
    });
    try {
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (!k || !k.startsWith("fased:mine:display-prefs-v1:")) continue;
        const parsed = JSON.parse(localStorage.getItem(k) || "{}");
        if (parsed && typeof parsed === "object") {
          parsed.chartHeightPx = null;
          parsed.fontScale = "default";
          parsed.cornerStyle = "sharp";
          parsed.highContrast = false;
          parsed.layoutPreset = "default";
          localStorage.setItem(k, JSON.stringify(parsed));
        }
      }
    } catch {
      // ignore storage issues
    }
    window.dispatchEvent(new CustomEvent(LAYOUT_RESET_EVENT));
  }, [update]);
  const t = useCallback(
    (key: string, values?: Record<string, string | number>) => {
      void catalogTick;
      return translate(language, key, values);
    },
    [language, catalogTick],
  );
  return useMemo(
    () => ({
      preferences,
      resolvedTheme,
      update,
      resetDisplayLayout,
      language,
      catalogTick,
      storageError,
      t,
    }),
    [
      preferences,
      resolvedTheme,
      update,
      resetDisplayLayout,
      language,
      catalogTick,
      storageError,
      t,
    ],
  );
}
const UIContext = createContext<ReturnType<typeof usePreferenceState> | null>(
  null,
);
export function UIProvider({ children }: { children: ReactNode }) {
  const value = usePreferenceState();
  return <UIContext.Provider value={value}>{children}</UIContext.Provider>;
}
export function useUI() {
  const value = useContext(UIContext);
  if (!value) throw Error("UIProvider required");
  return value;
}
const SHORTCUT_SCOPE_LABELS: Record<ShortcutScope, string> = {
  global: "Global",
  mine: "Mine",
  trade: "Trade",
  news: "News",
  tasks: "Tasks",
  chat: "Chat",
};

export function AppearanceSettings({
  onOpenShortcuts,
}: {
  onOpenShortcuts?: () => void;
}) {
  const { preferences, update, resetDisplayLayout, t, storageError } = useUI();
  const appearanceLabelId = useId();
  const fontLabelId = useId();
  const cornersLabelId = useId();
  const layoutLabelId = useId();
  const shortcutsLabelId = useId();
  return (
    <div className="appearance-settings">
      <div className="appearance-field">
        <span className="appearance-field-label" id={appearanceLabelId}>
          {t("Appearance")}
        </span>
        <div
          className="segmented-control appearance-segmented"
          role="group"
          aria-labelledby={appearanceLabelId}
        >
          {(
            [
              ["system", "System", Monitor],
              ["light", "Light", Sun],
              ["dark", "Dark", Moon],
            ] as const
          ).map(([v, label, Icon]) => (
            <button
              key={v}
              type="button"
              aria-pressed={preferences.theme === v}
              onClick={() => update({ theme: v })}
            >
              <Icon size={13} aria-hidden="true" />
              {t(label)}
            </button>
          ))}
        </div>
      </div>
      <label className="appearance-field">
        {t("Language")}
        <select
          aria-label={t("Language")}
          value={preferences.language}
          onChange={(e) =>
            update({ language: e.target.value as UIPreferences["language"] })
          }
        >
          <option value="system">{t("System")}</option>
          {Object.entries(languages).map(([code, name]) => (
            <option key={code} value={code} lang={code}>
              {name}
            </option>
          ))}
        </select>
      </label>

      <div className="appearance-field">
        <span className="appearance-field-label" id={fontLabelId}>
          {t("Text size")}
        </span>
        <div
          className="segmented-control appearance-segmented"
          role="group"
          aria-labelledby={fontLabelId}
        >
          {(
            [
              ["compact", "90%"],
              ["default", "100%"],
              ["large", "112%"],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              aria-pressed={preferences.fontScale === val}
              onClick={() => update({ fontScale: val })}
            >
              {label}
            </button>
          ))}
        </div>
      </div>

      <div className="appearance-field">
        <span className="appearance-field-label" id={cornersLabelId}>
          {t("Corners")}
        </span>
        <div
          className="segmented-control appearance-segmented"
          role="group"
          aria-labelledby={cornersLabelId}
        >
          {(
            [
              ["sharp", "Sharp"],
              ["soft", "Soft"],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              aria-pressed={preferences.cornerStyle === val}
              onClick={() => update({ cornerStyle: val })}
            >
              {t(label)}
            </button>
          ))}
        </div>
      </div>

      <div className="appearance-field appearance-field-full">
        <div className="appearance-field-header">
          <span className="appearance-field-label" id={layoutLabelId}>
            {t("Workspace layout")}
          </span>
          <div className="appearance-inline-actions">
            <button
              type="button"
              className="appearance-switch-btn"
              role="switch"
              aria-checked={preferences.highContrast}
              onClick={() =>
                update({ highContrast: !preferences.highContrast })
              }
            >
              <span>{t("High contrast")}</span>
              <span
                className={`appearance-switch-track${preferences.highContrast ? " is-on" : ""}`}
                aria-hidden="true"
              />
            </button>
            <button
              type="button"
              className="appearance-reset-btn"
              onClick={resetDisplayLayout}
            >
              <RotateCcw size={12} aria-hidden="true" />
              {t("Reset layout")}
            </button>
          </div>
        </div>
        <div
          className="segmented-control appearance-segmented"
          role="group"
          aria-labelledby={layoutLabelId}
        >
          {(
            [
              ["default", "Default"],
              ["flipped", "Flipped"],
              ["pro", "Pro"],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              aria-pressed={preferences.layoutPreset === val}
              onClick={() => update({ layoutPreset: val })}
            >
              {t(label)}
            </button>
          ))}
        </div>
      </div>

      <div className="appearance-field appearance-field-full">
        <div className="appearance-field-header">
          <span className="appearance-field-label" id={shortcutsLabelId}>
            {t("Keyboard shortcuts")}
          </span>
          {onOpenShortcuts && (
            <button
              type="button"
              className="appearance-reset-btn"
              onClick={onOpenShortcuts}
            >
              <CircleHelp size={12} aria-hidden="true" />
              {t("View shortcuts")} (?)
            </button>
          )}
        </div>
        <div
          className="segmented-control appearance-segmented appearance-shortcuts-scopes"
          role="group"
          aria-labelledby={shortcutsLabelId}
        >
          {SHORTCUT_SCOPES.map((scope) => {
            const enabled = preferences.shortcuts[scope];
            return (
              <button
                key={scope}
                type="button"
                aria-pressed={enabled}
                onClick={() =>
                  update({
                    shortcuts: {
                      ...preferences.shortcuts,
                      [scope]: !enabled,
                    },
                  })
                }
              >
                {t(SHORTCUT_SCOPE_LABELS[scope])}
              </button>
            );
          })}
        </div>
      </div>

      {storageError && (
        <p role="status">{t("Preferences cannot be saved in this browser.")}</p>
      )}
    </div>
  );
}
