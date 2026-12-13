import { describe, expect, it } from "vitest";
import {
  buildSnapshotFilename,
  computeSnapshotGeometry,
  DEFAULT_CHART_SNAPSHOT_PREFS,
  formatSnapshotTimestamp,
  loadChartSnapshotPrefs,
  resolveSnapshotPalette,
  saveChartSnapshotPrefs,
} from "./chart-snapshot-composer";

describe("chart-snapshot-composer", () => {
  it("computes 2x Retina geometry cleanly for header + footer permutations", () => {
    const full = computeSnapshotGeometry({
      sourceWidth: 1000,
      sourceHeight: 500,
      includeHeader: true,
      includeBrand: true,
      dpr: 2,
    });
    expect(full.dpr).toBe(2);
    expect(full.headerH).toBe(46);
    expect(full.footerH).toBe(38);
    expect(full.physicalW).toBe(full.logicalW * 2);
    expect(full.physicalH).toBe(full.logicalH * 2);

    const bare = computeSnapshotGeometry({
      sourceWidth: 1000,
      sourceHeight: 500,
      includeHeader: false,
      includeBrand: false,
      dpr: 2,
    });
    expect(bare.headerH).toBe(0);
    expect(bare.footerH).toBe(0);
    expect(bare.logicalH).toBeLessThan(full.logicalH);
  });

  it("uses exact Mint→Cyan dark and Teal→Sky light Fased brand gradients", () => {
    const dark = resolveSnapshotPalette("dark");
    expect(dark.isLight).toBe(false);
    expect(dark.brandStart).toBe("#12E7C5");
    expect(dark.brandEnd).toBe("#12CFFF");

    const light = resolveSnapshotPalette("light");
    expect(light.isLight).toBe(true);
    expect(light.brandStart).toBe("#0D9488");
    expect(light.brandEnd).toBe("#0284C7");
  });

  it("formats sanitized snapshot filenames and UTC timestamps", () => {
    const dt = new Date(Date.UTC(2026, 11, 13, 15, 22, 0));
    expect(buildSnapshotFilename("xyz:BTC/USDC", "15m", dt)).toBe(
      "fased-xyz-BTC-USDC-15m-20261213-1522.png",
    );
    const stamp = formatSnapshotTimestamp(dt, "UTC");
    expect(stamp).toContain("2026");
    expect(stamp).toContain("15:22");
    expect(stamp).toContain("UTC");
  });

  it("persists and restores ChartSnapshotPrefs safely", () => {
    const store = new Map<string, string>();
    const prevStorage = (globalThis as { localStorage?: Storage }).localStorage;
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => {
          store.set(k, String(v));
        },
        removeItem: (k: string) => {
          store.delete(k);
        },
        clear: () => {
          store.clear();
        },
      },
    });
    try {
      expect(loadChartSnapshotPrefs()).toEqual(DEFAULT_CHART_SNAPSHOT_PREFS);
      saveChartSnapshotPrefs({
        hidePositions: true,
        includeHeader: true,
        includeBrand: false,
      });
      expect(loadChartSnapshotPrefs()).toEqual({
        hidePositions: true,
        includeHeader: true,
        includeBrand: false,
      });
    } finally {
      if (prevStorage === undefined) {
        delete (globalThis as { localStorage?: Storage }).localStorage;
      } else {
        Object.defineProperty(globalThis, "localStorage", {
          configurable: true,
          value: prevStorage,
        });
      }
    }
  });
});
