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
import { Monitor, Moon, Sun } from "./icons";
import {
  ensureLanguageLoaded,
  isLanguageLoaded,
  languages,
  resolveLanguage,
  translate,
  type Language,
} from "./ui-language";

export type Theme = "system" | "light" | "dark";
export type UIPreferences = {
  theme: Theme;
  language: Language | "system";
  rail: boolean;
};
export const UI_PREFERENCES_KEY = "fased.ui-preferences.v1";
export const defaultPreferences: UIPreferences = {
  theme: "system",
  language: "system",
  rail: true,
};
export function parsePreferences(raw: string | null): UIPreferences {
  try {
    const v = JSON.parse(raw || "null");
    return {
      theme: ["system", "light", "dark"].includes(v?.theme)
        ? v.theme
        : "system",
      language:
        v?.language === "system" || Object.hasOwn(languages, v?.language)
          ? v.language
          : "system",
      rail: typeof v?.rail === "boolean" ? v.rail : true,
    };
  } catch {
    return { ...defaultPreferences };
  }
}
function load() {
  try {
    return parsePreferences(localStorage.getItem(UI_PREFERENCES_KEY));
  } catch {
    return { ...defaultPreferences };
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
    const next = { ...preferencesRef.current, ...patch };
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
      language,
      catalogTick,
      storageError,
      t,
    }),
    [
      preferences,
      resolvedTheme,
      update,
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
export function AppearanceSettings() {
  const { preferences, update, t, storageError } = useUI();
  const appearanceLabelId = useId();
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
      <label>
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
      {storageError && (
        <p role="status">{t("Preferences cannot be saved in this browser.")}</p>
      )}
    </div>
  );
}
