import { useRef, useEffect } from "react";
import type {
  ChartTimezoneId,
  ChartAppearanceConfig,
} from "./chart-appearance";
import type { ChartPriceScaleMode } from "../../market-data";

const CHART_RANGE_PRESETS = [
  { id: "1d", label: "1d", spanSec: 86_400 },
  { id: "5d", label: "5d", spanSec: 5 * 86_400 },
  { id: "1m", label: "1m", spanSec: 30 * 86_400 },
  { id: "3m", label: "3m", spanSec: 90 * 86_400 },
  { id: "6m", label: "6m", spanSec: 180 * 86_400 },
  { id: "1y", label: "1y", spanSec: 365 * 86_400 },
  { id: "all", label: "All", spanSec: 0 },
] as const;

function formatChartFooterClock(now: Date, tz: ChartTimezoneId): string {
  const timeZone = tz === "local" ? undefined : tz;
  let hhmmss = "";
  try {
    hhmmss = new Intl.DateTimeFormat("en-GB", {
      hour12: false,
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      ...(timeZone ? { timeZone } : {}),
    }).format(now);
  } catch {
    hhmmss = now.toTimeString().slice(0, 8);
  }
  let tzTag = "UTC";
  if (tz === "UTC") {
    tzTag = "UTC";
  } else if (tz === "local") {
    const offsetMin = -now.getTimezoneOffset();
    if (offsetMin === 0) {
      tzTag = "UTC";
    } else {
      const sign = offsetMin > 0 ? "+" : "-";
      const absMin = Math.abs(offsetMin);
      const hrs = Math.floor(absMin / 60);
      const mins = absMin % 60;
      tzTag =
        mins > 0
          ? `UTC${sign}${hrs}:${String(mins).padStart(2, "0")}`
          : `UTC${sign}${hrs}`;
    }
  } else {
    try {
      const parts = new Intl.DateTimeFormat("en-US", {
        timeZone,
        timeZoneName: "shortOffset",
      }).formatToParts(now);
      const raw = parts.find((p) => p.type === "timeZoneName")?.value ?? "UTC";
      tzTag = raw === "GMT" ? "UTC" : raw.replace(/^GMT/, "UTC");
    } catch {
      tzTag = tz;
    }
  }
  return `${hhmmss} (${tzTag})`;
}

export function ChartBrand({
  tileId,
  placement,
  opacity,
}: {
  tileId: string;
  placement: ChartAppearanceConfig["scales"]["placement"];
  opacity: number;
}) {
  return (
    <div
      className={`trd-chart-watermark-brand ${
        placement === "left" ? "is-right" : "is-left"
      }`}
      data-testid={`chart-watermark-brand-${tileId}`}
      aria-hidden="true"
      style={{
        opacity: opacity / 100,
      }}
    >
      <svg viewBox="0 0 1024 1024" width={13} height={13} aria-hidden="true">
        <path
          d="M 501 64.680 C 398.727 68.121, 303.198 118.670, 240.500 202.523 C 207.575 246.557, 186.023 296.254, 176.005 351.242 L 174.777 357.983 170.638 359.026 C 138.268 367.182, 115.655 387.731, 104.891 418.771 C 100.462 431.543, 100.012 439.686, 100.006 507.178 C 100 575.646, 100.289 580.675, 105.082 595.500 C 115.504 627.734, 141.700 650.078, 177.190 657.006 C 182.754 658.092, 182.917 658.220, 184.599 662.808 C 207.655 725.711, 251.222 783.456, 306.811 824.795 C 337.999 847.988, 377.288 867.543, 413.616 877.955 C 452.104 888.986, 480.488 892.640, 520.496 891.711 C 546.781 891.101, 566.229 888.687, 590 883.084 C 653.663 868.078, 709.969 836.347, 757.094 788.917 C 790.575 755.220, 815.945 716.546, 836.832 667.365 L 840.597 658.500 846.048 657.259 C 868.914 652.054, 882.882 644.379, 897.079 629.218 C 908.082 617.468, 915.308 604.239, 919.662 587.871 C 921.156 582.254, 921.396 573.625, 921.695 515 C 922.071 441.441, 921.638 432.773, 916.881 418.500 C 906.997 388.847, 884.733 368.044, 853 358.810 C 847.988 357.351, 848.809 359.225, 844.536 339.500 C 830.140 273.040, 798.803 215.008, 750.820 165.949 C 726.216 140.792, 693.387 116.710, 661 100.058 C 635.640 87.020, 599.912 75.063, 570 69.604 C 551.178 66.169, 520.920 64.009, 501 64.680 M 233.147 472.031 C 224.180 473.885, 214.881 481.579, 210.826 490.500 C 207.662 497.462, 207.701 507.536, 210.919 514.770 C 213.964 521.615, 222.202 529.213, 229.238 531.666 C 234.302 533.431, 244.935 533.487, 512 533.146 L 789.500 532.792 795.247 530.261 C 808.075 524.610, 815.373 510.817, 812.828 497.032 C 811.468 489.668, 809.038 485.211, 803.699 480.290 C 795.165 472.424, 795.805 472.559, 764.500 472 C 712.854 471.078, 237.625 471.106, 233.147 472.031"
          fill="currentColor"
          fillRule="evenodd"
        />
      </svg>
      <span>fased.ai</span>
    </div>
  );
}
type ChartRange = { id: string; label: string; spanSec: number };
type ScaleTile = {
  id: string;
  priceScaleMode?: ChartPriceScaleMode;
  invertScale?: boolean;
};
export function ChartFooter({
  tile,
  chartAppearance,
  t,
  activeRangePreset,
  ranges = CHART_RANGE_PRESETS,
  onRange,
  onReset,
  onSettings,
  onChangeTile,
}: {
  tile: ScaleTile;
  chartAppearance: ChartAppearanceConfig;
  t: (key: string) => string;
  activeRangePreset: string;
  ranges?: readonly ChartRange[];
  onRange: (preset: ChartRange) => void;
  onReset: () => void;
  onSettings: () => void;
  onChangeTile: (tile: ScaleTile) => void;
}) {
  const footerClockRef = useRef<HTMLSpanElement | null>(null);
  useEffect(() => {
    const tz = chartAppearance.symbol.timezone;
    const renderClock = () => {
      if (footerClockRef.current) {
        footerClockRef.current.textContent = formatChartFooterClock(
          new Date(),
          tz,
        );
      }
    };
    renderClock();
    const timer = window.setInterval(renderClock, 1000);
    return () => window.clearInterval(timer);
  }, [chartAppearance.symbol.timezone]);

  return (
    <footer
      className="trd-chart-footer"
      data-testid={`chart-footer-${tile.id}`}
    >
      <div
        className="trd-chart-footer-ranges"
        role="group"
        aria-label={t("Chart range")}
      >
        {ranges.map((preset) => (
          <button
            key={preset.id}
            type="button"
            className={`trd-chart-footer-btn mono ${activeRangePreset === preset.id ? "is-active" : ""}`}
            data-testid={`chart-range-preset-${preset.id}-${tile.id}`}
            onClick={() => {
              onRange(preset);
            }}
          >
            {preset.label}
          </button>
        ))}
      </div>
      <div className="trd-chart-footer-right">
        <button
          type="button"
          className="trd-chart-footer-clock mono"
          data-testid={`chart-footer-clock-${tile.id}`}
          title={t("Timezone — open chart settings")}
          onClick={() => {
            onSettings();
          }}
        >
          <span ref={footerClockRef}>
            {formatChartFooterClock(
              new Date(),
              chartAppearance.symbol.timezone,
            )}
          </span>
        </button>
        {chartAppearance.scales.scaleModesVisibility !== "hidden" && (
          <>
            <span className="trd-chart-footer-sep" aria-hidden="true" />
            <div
              className="trd-chart-footer-scales"
              role="group"
              aria-label={t("Price scale")}
              data-testid={`chart-scale-bar-${tile.id}`}
            >
              <button
                type="button"
                className={`trd-chart-footer-btn mono ${tile.priceScaleMode === "pct" ? "is-active" : ""}`}
                data-testid={`chart-scale-pct-${tile.id}`}
                title={t("Percentage")}
                aria-pressed={tile.priceScaleMode === "pct"}
                onClick={() =>
                  onChangeTile({
                    ...tile,
                    priceScaleMode:
                      tile.priceScaleMode === "pct" ? "normal" : "pct",
                  })
                }
              >
                %
              </button>
              <button
                type="button"
                className={`trd-chart-footer-btn mono ${tile.priceScaleMode === "log" ? "is-active" : ""}`}
                data-testid={`chart-scale-log-${tile.id}`}
                title={t("Logarithmic")}
                aria-pressed={tile.priceScaleMode === "log"}
                onClick={() =>
                  onChangeTile({
                    ...tile,
                    priceScaleMode:
                      tile.priceScaleMode === "log" ? "normal" : "log",
                  })
                }
              >
                log
              </button>
              <button
                type="button"
                className="trd-chart-footer-btn mono"
                data-testid={`chart-scale-auto-${tile.id}`}
                title={t("Auto scale & reset view")}
                onClick={() => {
                  onReset();
                }}
              >
                auto
              </button>
              <button
                type="button"
                className={`trd-chart-footer-btn mono ${tile.invertScale ? "is-active" : ""}`}
                data-testid={`chart-scale-inv-${tile.id}`}
                title={t("Invert scale")}
                aria-pressed={Boolean(tile.invertScale)}
                onClick={() =>
                  onChangeTile({
                    ...tile,
                    invertScale: !tile.invertScale,
                  })
                }
              >
                inv
              </button>
            </div>
          </>
        )}
      </div>
    </footer>
  );
}
