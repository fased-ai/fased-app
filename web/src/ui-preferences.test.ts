import { describe, expect, it } from "vitest";
import { parsePreferences, defaultPreferences } from "./ui-preferences";
import {
  clearLoadedLanguagesForTest,
  ensureLanguageLoaded,
  isLanguageLoaded,
  languages,
  registerCatalog,
  resolveLanguage,
  translate,
} from "./ui-language";
import { catalog, copyKeys, trCatalog } from "./ui-language-catalog";
describe("UI preferences", () => {
  it("translates reachable setup and agent controls while preserving owner content", () => {
    expect(translate("ru", "Refresh records")).toBe("Обновить записи");
    expect(translate("es", "Notifications")).toBe("Notificaciones");
    expect(translate("zh", "Appearance")).toBe("外观");
    expect(translate("ko", "Settings")).toBe("설정");
    expect(translate("tr", "Settings")).toBe("Ayarlar");
    expect(translate("tr", "Round")).toBe("Tur");
    expect(
      translate("tr", "Step {step} of {total}", { step: 1, total: 3 }),
    ).toContain("1");
    expect(translate("ru", "Owner fact: 250 SOL")).toBe("Owner fact: 250 SOL");
    expect(translate("es", " Open Chat ")).toBe(" Abrir Chat ");
    expect(
      translate("zh", "Step {step} of {total}", { step: 1, total: 3 }),
    ).toBe("第 1 步，共 3 步");
    expect(translate("ko", "Handoff from {model}")).toBe("{model}에서 인계됨");
  });
  it("translates finite Chat and credential permissions without changing values", () => {
    for (const language of ["ru", "es", "zh", "ko"] as const) {
      expect(translate(language, "Archived conversations")).not.toBe(
        "Archived conversations",
      );
      const limits = translate(
        language,
        "{count} replies · {minutes} minutes",
        { count: 20, minutes: 15 },
      );
      expect(limits).toContain("20");
      expect(limits).toContain("15");
      expect(limits).not.toContain("{count}");
      expect(translate(language, "Archive conversation")).not.toBe(
        "Archive conversation",
      );
    }
  });
  it("refuses corrupt or unsupported browser values without touching application state", () => {
    for (const value of [
      null,
      "invalid",
      "null",
      "[]",
      '{"theme":"bright","language":"toString","rail":"false","fontScale":"huge","cornerStyle":"round","layoutPreset":"chaos","highContrast":"yes"}',
    ])
      expect(parsePreferences(value)).toEqual(defaultPreferences);
    expect(
      parsePreferences(
        '{"theme":"light","language":"ko","rail":false,"credential":"ignored"}',
      ),
    ).toEqual({
      ...defaultPreferences,
      theme: "light",
      language: "ko",
      rail: false,
    });
    expect(
      parsePreferences(
        '{"theme":"dark","fontScale":"large","cornerStyle":"soft","layoutPreset":"flipped","highContrast":true,"shortcuts":{"global":false,"mine":true}}',
      ),
    ).toEqual({
      ...defaultPreferences,
      theme: "dark",
      fontScale: "large",
      cornerStyle: "soft",
      layoutPreset: "flipped",
      highContrast: true,
      shortcuts: {
        ...defaultPreferences.shortcuts,
        global: false,
        mine: true,
      },
    });
  });
  it("resolves browser languages and provides complete shipped interface catalogs", () => {
    expect(resolveLanguage("system", ["fr-FR", "zh-TW"])).toBe("zh");
    expect(resolveLanguage("system", ["es-MX"])).toBe("es");
    expect(resolveLanguage("system", ["tr-TR"])).toBe("tr");
    expect(resolveLanguage("system", ["ja-JP"])).toBe("en");
    expect(resolveLanguage("ru", ["en"])).toBe("ru");
    expect(resolveLanguage("constructor", [])).toBe("en");
    for (const language of Object.keys(languages) as (keyof typeof languages)[])
      for (const key of copyKeys) expect(translate(language, key)).toBeTruthy();
    expect(translate("ko", "Owner-authored saved headline")).toBe(
      "Owner-authored saved headline",
    );
    expect(translate("ru", "constructor")).toBe("constructor");
    expect(translate("es", "toString")).toBe("toString");
    expect(isLanguageLoaded("en")).toBe(true);
  });
  it("loads non-English locales lazily one language at a time", async () => {
    clearLoadedLanguagesForTest();
    try {
      expect(isLanguageLoaded("en")).toBe(true);
      expect(isLanguageLoaded("es")).toBe(false);
      expect(isLanguageLoaded("ru")).toBe(false);
      await ensureLanguageLoaded("es");
      expect(isLanguageLoaded("es")).toBe(true);
      expect(isLanguageLoaded("ru")).toBe(false);
      expect(isLanguageLoaded("zh")).toBe(false);
      expect(isLanguageLoaded("ko")).toBe(false);
      expect(isLanguageLoaded("tr")).toBe(false);
      expect(translate("es", "Notifications")).toBe("Notificaciones");
      expect(translate("ru", "Notifications")).toBe("Notifications");
      await ensureLanguageLoaded("tr");
      expect(isLanguageLoaded("tr")).toBe(true);
      expect(translate("tr", "Settings")).toBe("Ayarlar");
      expect(translate("tr", "Round")).toBe("Tur");
    } finally {
      clearLoadedLanguagesForTest();
      registerCatalog(catalog, trCatalog);
    }
  });
});
