import { beforeEach, describe, expect, it } from "vitest";
import {
  getTradingExecutionSoundPreset,
  getTradingSoundVolume,
  isTradingExecutionSoundEnabled,
  resolveNotificationSoundKind,
} from "../../notifications-audio";
import {
  BUILTIN_CHART_STYLE_PRESETS,
  CHART_APPEARANCE_STORAGE_KEY,
  colorWithOpacity,
  DEFAULT_CHART_APPEARANCE,
  deleteCustomChartPreset,
  loadChartAppearance,
  loadCustomChartPresets,
  resetChartAppearanceStoreForTest,
  sanitizeChartAppearance,
  saveChartAppearance,
  saveCustomChartPreset,
  setChartAppearancePreview,
  subscribeChartAppearance,
  syncChartAppearanceAudio,
} from "./chart-appearance";

describe("chart-appearance store and presets", () => {
  const mem = new Map<string, string>();
  const mockStorage: Storage = {
    get length() {
      return mem.size;
    },
    clear: () => mem.clear(),
    getItem: (k: string) => mem.get(k) ?? null,
    key: (i: number) => Array.from(mem.keys())[i] ?? null,
    removeItem: (k: string) => {
      mem.delete(k);
    },
    setItem: (k: string, v: string) => {
      mem.set(k, String(v));
    },
  };

  beforeEach(() => {
    mem.clear();
    Object.defineProperty(globalThis, "localStorage", {
      value: mockStorage,
      configurable: true,
      writable: true,
    });
    resetChartAppearanceStoreForTest();
  });

  it("loads safe defaults with subtle brand watermark and hover OHLC", () => {
    const cfg = loadChartAppearance();
    expect(cfg.canvas.watermarkMode).toBe("brand");
    expect(cfg.canvas.watermarkOpacity).toBe(18);
    expect(cfg.statusLine.ohlcMode).toBe("hover");
    expect(cfg.scales.placement).toBe("right");
    expect(cfg.scales.scaleModesVisibility).toBe("hover");
    expect(cfg.trading.showPositionsAndOrders).toBe(true);
    expect(cfg.trading.showReverseButton).toBe(true);
  });

  it("sanitizes untrusted color inputs and clamps numeric ranges", () => {
    const clean = sanitizeChartAppearance({
      symbol: {
        bodyUpColor: "javascript:alert(1)",
        bodyDownColor: "#E0566F",
        precision: "99",
        timezone: "Mars/Olympus",
      },
      canvas: {
        vertGridOpacity: 999,
        horzGridOpacity: -50,
        watermarkOpacity: 200,
        scaleFontSize: 42,
      },
      trading: {
        executionSoundVolume: -10,
      },
    });
    expect(clean.symbol.bodyUpColor).toBe("");
    expect(clean.symbol.bodyDownColor).toBe("#E0566F");
    expect(clean.symbol.precision).toBe("default");
    expect(clean.symbol.timezone).toBe("local");
    expect(clean.canvas.vertGridOpacity).toBe(100);
    expect(clean.canvas.horzGridOpacity).toBe(5);
    expect(clean.canvas.watermarkOpacity).toBe(45);
    expect(clean.canvas.scaleFontSize).toBe(14);
    expect(clean.trading.executionSoundVolume).toBe(0);
  });

  it("persists appearance changes, emits live preview updates, and saves/deletes custom presets", () => {
    let calls = 0;
    const unsub = subscribeChartAppearance(() => {
      calls += 1;
    });

    const mono = BUILTIN_CHART_STYLE_PRESETS.find(
      (p) => p.id === "monochrome-pro",
    )!;
    setChartAppearancePreview(mono.config);
    expect(calls).toBe(1);
    setChartAppearancePreview(null);
    expect(calls).toBe(2);

    saveChartAppearance(mono.config);
    expect(mem.has(CHART_APPEARANCE_STORAGE_KEY)).toBe(true);
    expect(loadChartAppearance().symbol.bodyUpColor).toBe("#D8DEE9");

    const saved = saveCustomChartPreset("Night Desk", mono.config);
    expect(saved).toHaveLength(1);
    expect(loadCustomChartPresets()[0].name).toBe("Night Desk");

    const afterDel = deleteCustomChartPreset(saved[0].id);
    expect(afterDel).toHaveLength(0);
    unsub();
  });

  it("computes scaled rgba opacity cleanly for hex and rgba colors", () => {
    expect(colorWithOpacity("#38BDF8", 50)).toBe("rgba(56, 189, 248, 0.500)");
    expect(colorWithOpacity("#fff", 25)).toBe("rgba(255, 255, 255, 0.250)");
    expect(colorWithOpacity("rgba(148, 163, 184, 0.2)", 50)).toBe(
      "rgba(148, 163, 184, 0.100)",
    );
    expect(colorWithOpacity("#123456", 100)).toBe("#123456");
    expect(DEFAULT_CHART_APPEARANCE.events.showAlertLines).toBe(true);
  });

  it("wires execution sound preset, volume, and mute toggle into live fill resolution", () => {
    const custom: typeof DEFAULT_CHART_APPEARANCE = {
      ...DEFAULT_CHART_APPEARANCE,
      trading: {
        ...DEFAULT_CHART_APPEARANCE.trading,
        executionSoundEnabled: true,
        executionSoundVolume: 85,
        executionSoundPreset: "win",
      },
    };
    saveChartAppearance(custom);
    expect(isTradingExecutionSoundEnabled()).toBe(true);
    expect(getTradingExecutionSoundPreset()).toBe("win");
    expect(getTradingSoundVolume()).toBe(85);
    expect(
      resolveNotificationSoundKind({
        sound: "fill",
        source: "trade",
        category: "fill",
      }),
    ).toBe("win");
    // Non-fill alerts keep their original sound kind.
    expect(
      resolveNotificationSoundKind({
        sound: "error",
        source: "trade",
        category: "alert",
      }),
    ).toBe("error");

    saveChartAppearance({
      ...custom,
      trading: { ...custom.trading, executionSoundEnabled: false },
    });
    expect(isTradingExecutionSoundEnabled()).toBe(false);
    expect(getTradingSoundVolume()).toBe(0);
    expect(
      resolveNotificationSoundKind({
        sound: "fill",
        source: "trade",
        category: "fill",
      }),
    ).toBeNull();

    // Persisted preset rehydrates on cold syncChartAppearanceAudio().
    resetChartAppearanceStoreForTest();
    expect(getTradingExecutionSoundPreset()).toBe("fill");
    syncChartAppearanceAudio();
    expect(getTradingExecutionSoundPreset()).toBe("win");
    expect(isTradingExecutionSoundEnabled()).toBe(false);
  });
});

it("shares the Trade corner brand and price scale controls with Mine", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { ChartBrand, ChartFooter } = await import("./ChartChrome");
  const brand = renderToStaticMarkup(
    createElement(ChartBrand, {
      tileId: "mine",
      placement: "right",
      opacity: 18,
    }),
  );
  expect(brand).toContain("trd-chart-watermark-brand is-left");
  expect(brand).toContain("<svg");
  expect(brand).toContain("fased.ai");
  expect(brand).not.toContain("BTC");
  const footer = renderToStaticMarkup(
    createElement(ChartFooter, {
      tile: { id: "mine", priceScaleMode: "log", invertScale: false },
      chartAppearance: DEFAULT_CHART_APPEARANCE,
      activeRangePreset: "",
      onRange: () => {},
      onChangeTile: () => {},
      onReset: () => {},
      onSettings: () => {},
      t: (s: string) => s,
    }),
  );
  for (const key of ["pct", "log", "auto", "inv"])
    expect(footer).toContain("chart-scale-" + key + "-mine");
  expect(footer).toContain("chart-footer-clock-mine");
});
