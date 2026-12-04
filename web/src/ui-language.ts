import { previewEnglish } from "./ui-language-preview";

export const languages = {
  en: "English",
  ru: "Русский",
  es: "Español",
  zh: "简体中文",
  ko: "한국어",
} as const;
export type Language = keyof typeof languages;
export type LocaleRow = readonly [string, string, string, string];
export type LocaleCatalog = Record<string, LocaleRow>;

type NonEnglishLanguage = Exclude<Language, "en">;
const localeIndex: Record<NonEnglishLanguage, 0 | 1 | 2 | 3> = {
  ru: 0,
  es: 1,
  zh: 2,
  ko: 3,
};
const loadedLocales = new Map<NonEnglishLanguage, Record<string, string>>();
const loadingPromises = new Map<NonEnglishLanguage, Promise<void>>();

export function registerCatalog(rows: LocaleCatalog): void {
  for (const [lang, idx] of Object.entries(localeIndex) as [
    NonEnglishLanguage,
    0 | 1 | 2 | 3,
  ][]) {
    const dict: Record<string, string> = {};
    for (const [key, row] of Object.entries(rows)) {
      dict[key] = row[idx];
    }
    loadedLocales.set(lang, dict);
  }
}

export function clearLoadedLanguagesForTest(): void {
  loadedLocales.clear();
  loadingPromises.clear();
}

export function isLanguageLoaded(language: Language): boolean {
  return language === "en" || loadedLocales.has(language);
}

function importLocaleModule(
  language: NonEnglishLanguage,
): Promise<{ locale: Record<string, string> }> {
  switch (language) {
    case "ru":
      return import("virtual:fased-locale/ru");
    case "es":
      return import("virtual:fased-locale/es");
    case "zh":
      return import("virtual:fased-locale/zh");
    case "ko":
      return import("virtual:fased-locale/ko");
  }
}

export function ensureLanguageLoaded(language: Language): Promise<void> {
  if (language === "en" || loadedLocales.has(language))
    return Promise.resolve();
  let pending = loadingPromises.get(language);
  if (!pending) {
    pending = importLocaleModule(language)
      .then(({ locale }) => {
        loadedLocales.set(language, locale);
      })
      .finally(() => {
        loadingPromises.delete(language);
      });
    loadingPromises.set(language, pending);
  }
  return pending;
}

// Interface copy only. Never translate user records, model output or server receipts.
export function translate(
  language: Language,
  key: string,
  values: Record<string, string | number> = {},
): string {
  const normalized = key.trim();
  let translated: string | undefined;
  if (language === "en") {
    if (Object.hasOwn(previewEnglish, normalized)) {
      translated = previewEnglish[normalized];
    }
  } else {
    const dict = loadedLocales.get(language);
    if (dict && Object.hasOwn(dict, normalized)) {
      translated = dict[normalized];
    } else if (Object.hasOwn(previewEnglish, normalized)) {
      translated = previewEnglish[normalized];
    }
  }
  const result =
    translated === undefined
      ? key
      : key.slice(0, key.indexOf(normalized)) +
        translated +
        key.slice(key.indexOf(normalized) + normalized.length);
  return result.replace(/\{(\w+)\}/g, (match, name: string) =>
    Object.hasOwn(values, name) ? String(values[name]) : match,
  );
}

export function resolveLanguage(
  value: string,
  browser: readonly string[],
): Language {
  if (Object.hasOwn(languages, value)) return value as Language;
  if (value === "system")
    for (const locale of browser) {
      const code = locale.toLowerCase().split(/[-_]/)[0];
      if (Object.hasOwn(languages, code)) return code as Language;
    }
  return "en";
}
