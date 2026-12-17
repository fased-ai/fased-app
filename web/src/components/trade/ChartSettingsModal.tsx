import "./ChartSettingsModal.css";
import { useEffect, useRef, useState } from "react";
import {
  Calendar,
  CandlestickChart,
  ChevronDown,
  List,
  Pencil,
  Plus,
  Radio,
  RotateCcw,
  SlidersHorizontal,
  Trash2,
  TrendingUp,
  Upload,
  Volume2,
  VolumeX,
} from "../../icons";
import {
  playTradingSound,
  type TradingSoundKind,
} from "../../notifications-audio";
import { Dialog } from "../shared";
import {
  BUILTIN_CHART_STYLE_PRESETS,
  CHART_COLOR_SWATCHES,
  cloneChartAppearance,
  DEFAULT_CHART_APPEARANCE,
  deleteCustomChartPreset,
  loadCustomChartPresets,
  saveChartAppearance,
  saveCustomChartPreset,
  setChartAppearancePreview,
  type ChartAppearanceConfig,
  type ChartAppearancePreset,
  type ChartLineDashStyle,
  type ChartPrecisionMode,
  type ChartTimezoneId,
  type ChartWatermarkMode,
} from "./chart-appearance";

export type ChartSettingsTab =
  "symbol" | "status" | "scales" | "canvas" | "trading" | "events";

const TABS: readonly {
  id: ChartSettingsTab;
  label: string;
  Icon: typeof CandlestickChart;
}[] = [
  { id: "symbol", label: "Symbol", Icon: CandlestickChart },
  { id: "status", label: "Status line", Icon: List },
  { id: "scales", label: "Scales & lines", Icon: SlidersHorizontal },
  { id: "canvas", label: "Canvas", Icon: Pencil },
  { id: "trading", label: "Trading", Icon: TrendingUp },
  { id: "events", label: "Events & Data", Icon: Calendar },
];

const SOUND_PRESETS: readonly { id: TradingSoundKind; label: string }[] = [
  { id: "fill", label: "Execution chime" },
  { id: "live", label: "Soft ping" },
  { id: "closing", label: "Double bell" },
  { id: "win", label: "Target chord" },
  { id: "sweep", label: "Pulse tone" },
  { id: "error", label: "Alert tone" },
];

const TIMEZONE_OPTIONS: readonly { id: ChartTimezoneId; label: string }[] = [
  { id: "local", label: "Exchange / Local" },
  { id: "UTC", label: "UTC" },
  { id: "America/New_York", label: "New York (ET)" },
  { id: "Europe/London", label: "London (GMT/BST)" },
  { id: "Asia/Tokyo", label: "Tokyo (JST)" },
  { id: "Asia/Singapore", label: "Singapore (SGT)" },
];

const PRECISION_OPTIONS: readonly { id: ChartPrecisionMode; label: string }[] =
  [
    { id: "default", label: "Default" },
    { id: "1", label: "1/10 (0.1)" },
    { id: "2", label: "1/100 (0.01)" },
    { id: "3", label: "1/1000 (0.001)" },
    { id: "4", label: "1/10000 (0.0001)" },
    { id: "5", label: "5 decimals" },
    { id: "6", label: "6 decimals" },
    { id: "8", label: "8 decimals" },
  ];

function ChartColorControl({
  value,
  fallback,
  ariaLabel,
  t,
  onChange,
}: {
  value: string;
  fallback: string;
  ariaLabel: string;
  t: (key: string) => string;
  onChange: (next: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (wrapRef.current?.contains(e.target as Node)) return;
      setOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [open]);

  const effective = value || fallback;
  return (
    <div className="csm-color-wrap" ref={wrapRef}>
      <button
        type="button"
        className={`csm-color-swatch ${value ? "" : "is-theme-default"}`}
        aria-label={ariaLabel}
        title={value ? value : `${t("Theme default")} (${fallback})`}
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span
          className="csm-color-chip"
          style={{ backgroundColor: effective }}
        />
      </button>
      {open && (
        <div className="csm-color-pop" role="dialog" aria-label={ariaLabel}>
          <div className="csm-color-grid">
            {CHART_COLOR_SWATCHES.map((hex) => (
              <button
                key={hex}
                type="button"
                className={`csm-color-dot ${value.toLowerCase() === hex.toLowerCase() ? "is-selected" : ""}`}
                style={{ backgroundColor: hex }}
                aria-label={hex}
                title={hex}
                onClick={() => {
                  onChange(hex);
                  setOpen(false);
                }}
              />
            ))}
          </div>
          <div className="csm-color-foot">
            <label className="csm-color-native">
              <span>{t("Custom")}</span>
              <input
                type="color"
                value={effective.startsWith("#") ? effective : "#38bdf8"}
                onChange={(e) => onChange(e.target.value)}
              />
            </label>
            <button
              type="button"
              className="csm-color-reset"
              onClick={() => {
                onChange("");
                setOpen(false);
              }}
            >
              {t("Default")}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

function DashStyleSelect({
  value,
  ariaLabel,
  t,
  onChange,
}: {
  value: ChartLineDashStyle;
  ariaLabel: string;
  t: (key: string) => string;
  onChange: (next: ChartLineDashStyle) => void;
}) {
  return (
    <select
      className="csm-select is-compact"
      aria-label={ariaLabel}
      value={value}
      onChange={(e) => onChange(e.target.value as ChartLineDashStyle)}
    >
      <option value="dashed">{t("Dashed")}</option>
      <option value="dotted">{t("Dotted")}</option>
      <option value="solid">{t("Solid")}</option>
    </select>
  );
}

export function ChartSettingsModal({
  mineAppearance,
  mining = false,
  tileId,
  initialConfig,
  initialTab = "symbol",
  isTileRecorded,
  recorderBusy,
  t,
  onToggleRecording,
  onOpenUploadData,
  onResetView,
  onClose,
}: {
  tileId: string;
  initialConfig: ChartAppearanceConfig;
  mining?: boolean;
  mineAppearance?: {
    preview: (config: ChartAppearanceConfig | null) => void;
    save: (config: ChartAppearanceConfig) => void;
  };
  initialTab?: ChartSettingsTab;
  isTileRecorded: boolean;
  recorderBusy: boolean;
  t: (key: string) => string;
  onToggleRecording: () => void;
  onOpenUploadData?: () => void;
  onResetView: () => void;
  onClose: () => void;
}) {
  const [activeTab, setActiveTab] = useState<ChartSettingsTab>(
    mining && initialTab === "trading" ? "symbol" : initialTab,
  );
  const [draft, setDraft] = useState<ChartAppearanceConfig>(() =>
    cloneChartAppearance(initialConfig),
  );
  const [presetMenuOpen, setPresetMenuOpen] = useState(false);
  const [savingPreset, setSavingPreset] = useState(false);
  const [presetNameDraft, setPresetNameDraft] = useState("");
  const [customPresets, setCustomPresets] = useState<ChartAppearancePreset[]>(
    () => loadCustomChartPresets(),
  );
  const presetRef = useRef<HTMLDivElement>(null);
  const committedRef = useRef(false);

  // Live preview every edit on the canvas behind the modal; revert cleanly on Cancel / unmount.
  useEffect(() => {
    if (mineAppearance) mineAppearance.preview(draft);
    else setChartAppearancePreview(draft);
  }, [draft, mineAppearance]);

  useEffect(() => {
    return () => {
      if (!committedRef.current && !mineAppearance) {
        setChartAppearancePreview(null);
      }
    };
  }, []);

  useEffect(() => {
    if (!presetMenuOpen) return;
    const onDown = (e: MouseEvent) => {
      if (presetRef.current?.contains(e.target as Node)) return;
      setPresetMenuOpen(false);
      setSavingPreset(false);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [presetMenuOpen]);

  const patchSection = <K extends keyof ChartAppearanceConfig>(
    section: K,
    patch: Partial<ChartAppearanceConfig[K]>,
  ) => {
    setDraft((prev) => ({
      ...prev,
      [section]: {
        ...prev[section],
        ...patch,
      },
    }));
  };

  const handleCancel = () => {
    committedRef.current = false;
    if (mineAppearance) mineAppearance.preview(null);
    else setChartAppearancePreview(null);
    onClose();
  };

  const handleApply = () => {
    committedRef.current = true;
    if (mineAppearance) mineAppearance.save(draft);
    else saveChartAppearance(draft);
    onClose();
  };

  const handleApplyPreset = (preset: ChartAppearancePreset) => {
    setDraft(cloneChartAppearance(preset.config));
    setPresetMenuOpen(false);
  };

  const handleSavePreset = () => {
    const trimmed = presetNameDraft.trim();
    if (!trimmed) return;
    setCustomPresets(saveCustomChartPreset(trimmed, draft));
    setPresetNameDraft("");
    setSavingPreset(false);
  };

  return (
    <Dialog
      title={t("Chart settings")}
      onClose={handleCancel}
      className="chart-settings-modal"
      wide
    >
      <div className="csm-shell" data-testid={`chart-settings-modal-${tileId}`}>
        <div className="csm-body">
          <nav
            className="csm-rail"
            aria-label={t("Chart settings sections")}
            role="tablist"
          >
            {TABS.filter(
              (tab) =>
                (!mining || tab.id !== "trading") &&
                (!mineAppearance ||
                  ["symbol", "scales", "canvas"].includes(tab.id)),
            ).map(({ id, label, Icon }) => (
              <button
                key={id}
                type="button"
                role="tab"
                aria-selected={activeTab === id}
                data-testid={`chart-settings-tab-${id}`}
                className={`csm-tab-btn ${activeTab === id ? "is-active" : ""}`}
                onClick={() => setActiveTab(id)}
              >
                <Icon size={14} aria-hidden="true" />
                <span>{t(label)}</span>
              </button>
            ))}
          </nav>

          <div className="csm-pane" role="tabpanel">
            {activeTab === "symbol" && (
              <div className="csm-section-stack">
                <div className="csm-group-title">{t("Candles")}</div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    data-testid="csm-prev-close-color"
                    checked={draft.symbol.colorBasedOnPrevClose}
                    onChange={(e) =>
                      patchSection("symbol", {
                        colorBasedOnPrevClose: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Color bars based on previous close")}</span>
                </label>

                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      checked={draft.symbol.bodyEnabled}
                      onChange={(e) =>
                        patchSection("symbol", {
                          bodyEnabled: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Body")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.symbol.bodyUpColor}
                      fallback="#2FB88C"
                      ariaLabel={t("Bullish body color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("symbol", { bodyUpColor: c })
                      }
                    />
                    <ChartColorControl
                      value={draft.symbol.bodyDownColor}
                      fallback="#E0566F"
                      ariaLabel={t("Bearish body color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("symbol", { bodyDownColor: c })
                      }
                    />
                  </div>
                </div>

                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      checked={draft.symbol.borderEnabled}
                      onChange={(e) =>
                        patchSection("symbol", {
                          borderEnabled: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Borders")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.symbol.borderUpColor}
                      fallback="#2FB88C"
                      ariaLabel={t("Bullish border color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("symbol", { borderUpColor: c })
                      }
                    />
                    <ChartColorControl
                      value={draft.symbol.borderDownColor}
                      fallback="#E0566F"
                      ariaLabel={t("Bearish border color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("symbol", { borderDownColor: c })
                      }
                    />
                  </div>
                </div>

                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      checked={draft.symbol.wickEnabled}
                      onChange={(e) =>
                        patchSection("symbol", {
                          wickEnabled: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Wick")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.symbol.wickUpColor}
                      fallback="#2FB88C"
                      ariaLabel={t("Bullish wick color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("symbol", { wickUpColor: c })
                      }
                    />
                    <ChartColorControl
                      value={draft.symbol.wickDownColor}
                      fallback="#E0566F"
                      ariaLabel={t("Bearish wick color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("symbol", { wickDownColor: c })
                      }
                    />
                  </div>
                </div>

                <div className="csm-group-title">{t("Data display")}</div>
                <div className="csm-row">
                  <span>{t("Precision")}</span>
                  <select
                    className="csm-select"
                    aria-label={t("Precision")}
                    data-testid="csm-precision-select"
                    value={draft.symbol.precision}
                    onChange={(e) =>
                      patchSection("symbol", {
                        precision: e.target.value as ChartPrecisionMode,
                      })
                    }
                  >
                    {PRECISION_OPTIONS.map((opt) => (
                      <option key={opt.id} value={opt.id}>
                        {t(opt.label)}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="csm-row">
                  <span>{t("Timezone")}</span>
                  <select
                    className="csm-select"
                    aria-label={t("Timezone")}
                    data-testid="csm-timezone-select"
                    value={draft.symbol.timezone}
                    onChange={(e) =>
                      patchSection("symbol", {
                        timezone: e.target.value as ChartTimezoneId,
                      })
                    }
                  >
                    {TIMEZONE_OPTIONS.map((opt) => (
                      <option key={opt.id} value={opt.id}>
                        {t(opt.label)}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            )}

            {activeTab === "status" && (
              <div className="csm-section-stack">
                <div className="csm-group-title">{t("Instrument")}</div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.statusLine.showLogo}
                    onChange={(e) =>
                      patchSection("statusLine", { showLogo: e.target.checked })
                    }
                  />
                  <span>{t("Symbol badge")}</span>
                </label>
                <div className="csm-row">
                  <span>{t("Title")}</span>
                  <select
                    className="csm-select"
                    aria-label={t("Title")}
                    value={draft.statusLine.titleMode}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        titleMode: e.target.value as "ticker" | "description",
                      })
                    }
                  >
                    <option value="ticker">{t("Ticker")}</option>
                    <option value="description">{t("Description")}</option>
                  </select>
                </div>
                <div className="csm-row">
                  <span>{t("OHLC values")}</span>
                  <select
                    className="csm-select"
                    aria-label={t("OHLC values")}
                    data-testid="csm-ohlc-mode"
                    value={draft.statusLine.ohlcMode}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        ohlcMode: e.target.value as
                          "hover" | "always" | "hidden",
                      })
                    }
                  >
                    <option value="hover">{t("On hover")}</option>
                    <option value="always">{t("Always visible")}</option>
                    <option value="hidden">{t("Hidden")}</option>
                  </select>
                </div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.statusLine.showBarChange}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        showBarChange: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Bar change values")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.statusLine.showVolume}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        showVolume: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Volume")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.statusLine.showMarketStatus}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        showMarketStatus: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Market status pills")}</span>
                </label>

                <div className="csm-group-title">{t("Indicators")}</div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.statusLine.showIndicatorTitles}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        showIndicatorTitles: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Indicator titles")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.statusLine.showIndicatorValues}
                    onChange={(e) =>
                      patchSection("statusLine", {
                        showIndicatorValues: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Indicator values")}</span>
                </label>
              </div>
            )}

            {activeTab === "scales" && (
              <div className="csm-section-stack">
                <div className="csm-group-title">{t("Price scale")}</div>
                <div className="csm-row">
                  <span>{t("Scale modes (Auto / Log / %)")}</span>
                  <select
                    className="csm-select"
                    aria-label={t("Scale modes (Auto / Log / %)")}
                    data-testid="csm-scale-modes-vis"
                    value={draft.scales.scaleModesVisibility}
                    onChange={(e) =>
                      patchSection("scales", {
                        scaleModesVisibility: e.target.value as
                          "hover" | "always" | "hidden",
                      })
                    }
                  >
                    <option value="hover">{t("Visible on hover")}</option>
                    <option value="always">{t("Always visible")}</option>
                    <option value="hidden">{t("Hidden")}</option>
                  </select>
                </div>
                <div className="csm-row">
                  <span>{t("Scales placement")}</span>
                  <select
                    className="csm-select"
                    aria-label={t("Scales placement")}
                    data-testid="csm-scale-placement"
                    value={draft.scales.placement}
                    onChange={(e) =>
                      patchSection("scales", {
                        placement: e.target.value as "right" | "left",
                      })
                    }
                  >
                    <option value="right">{t("Right")}</option>
                    <option value="left">{t("Left")}</option>
                  </select>
                </div>

                <div className="csm-group-title">
                  {t("Price labels & lines")}
                </div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.scales.noOverlappingLabels}
                    onChange={(e) =>
                      patchSection("scales", {
                        noOverlappingLabels: e.target.checked,
                      })
                    }
                  />
                  <span>{t("No overlapping labels")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.scales.showPlusButton}
                    onChange={(e) =>
                      patchSection("scales", {
                        showPlusButton: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Price-axis + quick order / alert button")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.scales.showCountdown}
                    onChange={(e) =>
                      patchSection("scales", {
                        showCountdown: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Countdown to bar close")}</span>
                </label>
                <div className="csm-row">
                  <span>{t("Last price")}</span>
                  <div className="csm-controls">
                    <select
                      className="csm-select is-compact"
                      aria-label={t("Last price")}
                      value={draft.scales.lastPriceMode}
                      onChange={(e) =>
                        patchSection("scales", {
                          lastPriceMode: e.target.value as
                            "value_line" | "value" | "hidden",
                        })
                      }
                    >
                      <option value="value_line">{t("Value & line")}</option>
                      <option value="value">{t("Value only")}</option>
                      <option value="hidden">{t("Hidden")}</option>
                    </select>
                    <ChartColorControl
                      value={draft.scales.lastPriceLineColor}
                      fallback="#2FB88C"
                      ariaLabel={t("Last price line color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("scales", { lastPriceLineColor: c })
                      }
                    />
                  </div>
                </div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.scales.showHighLowLines}
                    onChange={(e) =>
                      patchSection("scales", {
                        showHighLowLines: e.target.checked,
                      })
                    }
                  />
                  <span>{t("High & low price lines")}</span>
                </label>
                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      data-testid="csm-session-breaks"
                      checked={draft.scales.showSessionBreaks}
                      onChange={(e) =>
                        patchSection("scales", {
                          showSessionBreaks: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Session breaks")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.scales.sessionBreakColor}
                      fallback="#38BDF8"
                      ariaLabel={t("Session break color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("scales", { sessionBreakColor: c })
                      }
                    />
                    <DashStyleSelect
                      value={draft.scales.sessionBreakStyle}
                      ariaLabel={t("Session break style")}
                      t={t}
                      onChange={(st) =>
                        patchSection("scales", { sessionBreakStyle: st })
                      }
                    />
                  </div>
                </div>
              </div>
            )}

            {activeTab === "canvas" && (
              <div className="csm-section-stack">
                <div className="csm-group-title">{t("Chart basic styles")}</div>
                <div className="csm-row">
                  <span>{t("Background")}</span>
                  <div className="csm-controls">
                    <select
                      className="csm-select is-compact"
                      aria-label={t("Background")}
                      data-testid="csm-bg-mode"
                      value={draft.canvas.bgMode}
                      onChange={(e) =>
                        patchSection("canvas", {
                          bgMode: e.target.value as "solid" | "gradient",
                        })
                      }
                    >
                      <option value="solid">{t("Solid")}</option>
                      <option value="gradient">{t("Gradient")}</option>
                    </select>
                    <ChartColorControl
                      value={draft.canvas.bgColor}
                      fallback="#0F1218"
                      ariaLabel={t("Background color")}
                      t={t}
                      onChange={(c) => patchSection("canvas", { bgColor: c })}
                    />
                    {draft.canvas.bgMode === "gradient" && (
                      <ChartColorControl
                        value={draft.canvas.bgBottomColor}
                        fallback="#0A0C10"
                        ariaLabel={t("Background bottom color")}
                        t={t}
                        onChange={(c) =>
                          patchSection("canvas", { bgBottomColor: c })
                        }
                      />
                    )}
                  </div>
                </div>

                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      data-testid="csm-vert-grid"
                      checked={draft.canvas.vertGridEnabled}
                      onChange={(e) =>
                        patchSection("canvas", {
                          vertGridEnabled: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Vertical grid lines")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.canvas.vertGridColor}
                      fallback="#1D222C"
                      ariaLabel={t("Vertical grid color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("canvas", { vertGridColor: c })
                      }
                    />
                    <input
                      type="range"
                      className="csm-slider"
                      min={10}
                      max={100}
                      value={draft.canvas.vertGridOpacity}
                      aria-label={t("Vertical grid opacity")}
                      onChange={(e) =>
                        patchSection("canvas", {
                          vertGridOpacity: Number(e.target.value),
                        })
                      }
                    />
                  </div>
                </div>

                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      data-testid="csm-horz-grid"
                      checked={draft.canvas.horzGridEnabled}
                      onChange={(e) =>
                        patchSection("canvas", {
                          horzGridEnabled: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Horizontal grid lines")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.canvas.horzGridColor}
                      fallback="#1D222C"
                      ariaLabel={t("Horizontal grid color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("canvas", { horzGridColor: c })
                      }
                    />
                    <input
                      type="range"
                      className="csm-slider"
                      min={10}
                      max={100}
                      value={draft.canvas.horzGridOpacity}
                      aria-label={t("Horizontal grid opacity")}
                      onChange={(e) =>
                        patchSection("canvas", {
                          horzGridOpacity: Number(e.target.value),
                        })
                      }
                    />
                  </div>
                </div>

                <div className="csm-row">
                  <span>{t("Crosshair lines")}</span>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.canvas.crosshairColor}
                      fallback="#868FA2"
                      ariaLabel={t("Crosshair color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("canvas", { crosshairColor: c })
                      }
                    />
                    <DashStyleSelect
                      value={draft.canvas.crosshairStyle}
                      ariaLabel={t("Crosshair style")}
                      t={t}
                      onChange={(st) =>
                        patchSection("canvas", { crosshairStyle: st })
                      }
                    />
                  </div>
                </div>

                <div className="csm-row">
                  <span>{t("Watermark")}</span>
                  <div className="csm-controls">
                    <select
                      className="csm-select is-compact"
                      aria-label={t("Watermark")}
                      data-testid="csm-watermark-mode"
                      value={draft.canvas.watermarkMode}
                      onChange={(e) =>
                        patchSection("canvas", {
                          watermarkMode: e.target.value as ChartWatermarkMode,
                        })
                      }
                    >
                      <option value="brand">{t("Corner brand")}</option>
                      <option value="symbol">{t("Symbol & TF")}</option>
                      <option value="both">{t("Brand + Symbol")}</option>
                      <option value="replay">{t("Replay only")}</option>
                      <option value="off">{t("Off")}</option>
                    </select>
                    <input
                      type="range"
                      className="csm-slider"
                      min={6}
                      max={40}
                      value={draft.canvas.watermarkOpacity}
                      aria-label={t("Watermark opacity")}
                      disabled={draft.canvas.watermarkMode === "off"}
                      onChange={(e) =>
                        patchSection("canvas", {
                          watermarkOpacity: Number(e.target.value),
                        })
                      }
                    />
                    <span className="csm-val mono">
                      {`${draft.canvas.watermarkOpacity}%`}
                    </span>
                  </div>
                </div>

                <div className="csm-group-title">{t("Scales")}</div>
                <div className="csm-row">
                  <span>{t("Text")}</span>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.canvas.scaleTextColor}
                      fallback="#868FA2"
                      ariaLabel={t("Scale text color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("canvas", { scaleTextColor: c })
                      }
                    />
                    <select
                      className="csm-select is-tiny mono"
                      aria-label={t("Scale font size")}
                      value={draft.canvas.scaleFontSize}
                      onChange={(e) =>
                        patchSection("canvas", {
                          scaleFontSize: Number(e.target.value),
                        })
                      }
                    >
                      {[10, 11, 12, 13, 14].map((sz) => (
                        <option key={sz} value={sz}>
                          {`${sz}px`}
                        </option>
                      ))}
                    </select>
                  </div>
                </div>
                <div className="csm-row">
                  <span>{t("Axis lines")}</span>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.canvas.axisLineColor}
                      fallback="#1D222C"
                      ariaLabel={t("Axis line color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("canvas", { axisLineColor: c })
                      }
                    />
                  </div>
                </div>
              </div>
            )}

            {activeTab === "trading" && (
              <div className="csm-section-stack">
                <div className="csm-group-title">{t("Execution")}</div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    data-testid="csm-buy-sell-btns"
                    checked={draft.trading.showBuySellButtons}
                    onChange={(e) =>
                      patchSection("trading", {
                        showBuySellButtons: e.target.checked,
                      })
                    }
                  />
                  <span>
                    {t("Buy / Sell buttons")}
                    <small className="csm-hint">
                      {t("Display quick Buy and Sell buttons on the chart")}
                    </small>
                  </span>
                </label>

                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.trading.oneClickTrading}
                    onChange={(e) =>
                      patchSection("trading", {
                        oneClickTrading: e.target.checked,
                      })
                    }
                  />
                  <span>
                    {t("One-click chart modify")}
                    <small className="csm-hint">
                      {t(
                        "Apply dragged order line moves immediately without confirm bar",
                      )}
                    </small>
                  </span>
                </label>

                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      checked={draft.trading.executionSoundEnabled}
                      onChange={(e) =>
                        patchSection("trading", {
                          executionSoundEnabled: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Execution sound")}</span>
                  </label>
                  <div className="csm-controls">
                    {draft.trading.executionSoundEnabled ? (
                      <Volume2 size={13} className="csm-ico-muted" />
                    ) : (
                      <VolumeX size={13} className="csm-ico-muted" />
                    )}
                    <input
                      type="range"
                      className="csm-slider"
                      min={0}
                      max={100}
                      disabled={!draft.trading.executionSoundEnabled}
                      value={draft.trading.executionSoundVolume}
                      aria-label={t("Execution sound volume")}
                      onChange={(e) =>
                        patchSection("trading", {
                          executionSoundVolume: Number(e.target.value),
                        })
                      }
                    />
                    <select
                      className="csm-select is-compact"
                      aria-label={t("Sound preset")}
                      disabled={!draft.trading.executionSoundEnabled}
                      value={draft.trading.executionSoundPreset}
                      onChange={(e) => {
                        const preset = e.target.value as TradingSoundKind;
                        patchSection("trading", {
                          executionSoundPreset: preset,
                        });
                        playTradingSound(preset, "all", {
                          force: true,
                          volumePct: draft.trading.executionSoundVolume,
                        });
                      }}
                    >
                      {SOUND_PRESETS.map((sp) => (
                        <option key={sp.id} value={sp.id}>
                          {t(sp.label)}
                        </option>
                      ))}
                    </select>
                  </div>
                </div>

                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.trading.showOnlyRejections}
                    onChange={(e) =>
                      patchSection("trading", {
                        showOnlyRejections: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Show only rejection notifications")}</span>
                </label>

                <div className="csm-group-title">{t("Appearance")}</div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.trading.showPositionsAndOrders}
                    onChange={(e) =>
                      patchSection("trading", {
                        showPositionsAndOrders: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Positions & orders on chart")}</span>
                </label>
                <label className="csm-row csm-check-row is-indented">
                  <input
                    type="checkbox"
                    disabled={!draft.trading.showPositionsAndOrders}
                    checked={draft.trading.showReverseButton}
                    onChange={(e) =>
                      patchSection("trading", {
                        showReverseButton: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Reverse position button")}</span>
                </label>
                <div className="csm-row is-indented">
                  <span>{t("Position PnL display")}</span>
                  <select
                    className="csm-select is-compact"
                    aria-label={t("Position PnL display")}
                    disabled={!draft.trading.showPositionsAndOrders}
                    value={draft.trading.pnlDisplayMode}
                    onChange={(e) =>
                      patchSection("trading", {
                        pnlDisplayMode: e.target.value as "usd" | "pct" | "r",
                      })
                    }
                  >
                    <option value="usd">{t("Currency ($)")}</option>
                    <option value="pct">{t("Percentage (%)")}</option>
                    <option value="r">{t("Risk multiple (R)")}</option>
                  </select>
                </div>
              </div>
            )}

            {activeTab === "events" && (
              <div className="csm-section-stack">
                <div className="csm-group-title">{t("Alerts")}</div>
                <div className="csm-row">
                  <label className="csm-check-inline">
                    <input
                      type="checkbox"
                      checked={draft.events.showAlertLines}
                      onChange={(e) =>
                        patchSection("events", {
                          showAlertLines: e.target.checked,
                        })
                      }
                    />
                    <span>{t("Alert lines on chart")}</span>
                  </label>
                  <div className="csm-controls">
                    <ChartColorControl
                      value={draft.events.alertLineColor}
                      fallback="#E2BD74"
                      ariaLabel={t("Alert line color")}
                      t={t}
                      onChange={(c) =>
                        patchSection("events", { alertLineColor: c })
                      }
                    />
                  </div>
                </div>
                <label className="csm-row csm-check-row is-indented">
                  <input
                    type="checkbox"
                    checked={draft.events.onlyActiveAlerts}
                    onChange={(e) =>
                      patchSection("events", {
                        onlyActiveAlerts: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Only active alerts")}</span>
                </label>

                <div className="csm-group-title">{t("Events & Overlays")}</div>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.events.showEconomicEvents}
                    onChange={(e) =>
                      patchSection("events", {
                        showEconomicEvents: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Economic events")}</span>
                </label>
                <label className="csm-row csm-check-row is-indented">
                  <input
                    type="checkbox"
                    disabled={!draft.events.showEconomicEvents}
                    checked={draft.events.onlyFutureEvents}
                    onChange={(e) =>
                      patchSection("events", {
                        onlyFutureEvents: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Only future events")}</span>
                </label>
                <label className="csm-row csm-check-row is-indented">
                  <input
                    type="checkbox"
                    disabled={!draft.events.showEconomicEvents}
                    checked={draft.events.showEventBreaks}
                    onChange={(e) =>
                      patchSection("events", {
                        showEventBreaks: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Event vertical breaks")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.events.showLatestNews}
                    onChange={(e) =>
                      patchSection("events", {
                        showLatestNews: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Latest news pins")}</span>
                </label>
                <label className="csm-row csm-check-row is-indented">
                  <input
                    type="checkbox"
                    disabled={!draft.events.showLatestNews}
                    checked={draft.events.newsBreakingOnly}
                    onChange={(e) =>
                      patchSection("events", {
                        newsBreakingOnly: e.target.checked,
                      })
                    }
                  />
                  <span>{t("Breaking headlines only")}</span>
                </label>
                <label className="csm-row csm-check-row">
                  <input
                    type="checkbox"
                    checked={draft.events.showBotPins}
                    onChange={(e) =>
                      patchSection("events", { showBotPins: e.target.checked })
                    }
                  />
                  <span>{t("Task & strategy pins")}</span>
                </label>

                <div className="csm-group-title">{t("Chart Data & Tools")}</div>
                <div className="csm-data-actions">
                  <button
                    type="button"
                    className={`csm-action-btn ${isTileRecorded ? "is-recording" : ""}`}
                    data-testid={`chart-record-toggle-${tileId}`}
                    aria-pressed={isTileRecorded}
                    disabled={recorderBusy}
                    onClick={onToggleRecording}
                  >
                    <Radio size={13} aria-hidden="true" />
                    <span>
                      {t(
                        isTileRecorded
                          ? "Recording 24/7"
                          : "Record Footprint 24/7",
                      )}
                    </span>
                  </button>
                  {onOpenUploadData && (
                    <button
                      type="button"
                      className="csm-action-btn"
                      data-testid={`chart-upload-data-${tileId}`}
                      onClick={() => {
                        handleApply();
                        onOpenUploadData();
                      }}
                    >
                      <Upload size={13} aria-hidden="true" />
                      <span>{t("Upload historical data")}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    className="csm-action-btn"
                    data-testid={`chart-reset-view-${tileId}`}
                    onClick={() => {
                      onResetView();
                    }}
                  >
                    <RotateCcw size={13} aria-hidden="true" />
                    <span>{t("Reset chart view")}</span>
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>

        <footer className="csm-footer">
          <div className="csm-preset-wrap" ref={presetRef}>
            <button
              type="button"
              className="csm-preset-btn"
              data-testid="csm-preset-trigger"
              aria-haspopup="menu"
              aria-expanded={presetMenuOpen}
              onClick={() => setPresetMenuOpen((v) => !v)}
            >
              <span>{t("Style preset")}</span>
              <ChevronDown size={12} aria-hidden="true" />
            </button>
            {presetMenuOpen && (
              <div
                className="csm-preset-menu"
                role="menu"
                data-testid="csm-preset-menu"
              >
                <div className="csm-preset-grp">{t("Built-in styles")}</div>
                {BUILTIN_CHART_STYLE_PRESETS.map((preset) => (
                  <button
                    key={preset.id}
                    type="button"
                    role="menuitem"
                    className="csm-preset-item"
                    data-testid={`csm-preset-${preset.id}`}
                    onClick={() => handleApplyPreset(preset)}
                  >
                    <span>{t(preset.name)}</span>
                  </button>
                ))}
                {customPresets.length > 0 && (
                  <>
                    <div className="csm-preset-grp">{t("Saved styles")}</div>
                    {customPresets.map((preset) => (
                      <div key={preset.id} className="csm-preset-custom-row">
                        <button
                          type="button"
                          role="menuitem"
                          className="csm-preset-item"
                          onClick={() => handleApplyPreset(preset)}
                        >
                          <span>{preset.name}</span>
                        </button>
                        <button
                          type="button"
                          className="csm-preset-del"
                          aria-label={t("Delete preset")}
                          onClick={() =>
                            setCustomPresets(deleteCustomChartPreset(preset.id))
                          }
                        >
                          <Trash2 size={11} aria-hidden="true" />
                        </button>
                      </div>
                    ))}
                  </>
                )}
                <div className="csm-preset-sep" />
                {savingPreset ? (
                  <div className="csm-preset-save-row">
                    <input
                      type="text"
                      className="csm-preset-input"
                      data-testid="csm-preset-name-input"
                      placeholder={t("Style name")}
                      maxLength={36}
                      value={presetNameDraft}
                      onChange={(e) => setPresetNameDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") handleSavePreset();
                      }}
                    />
                    <button
                      type="button"
                      className="csm-preset-save-go"
                      data-testid="csm-preset-save-submit"
                      onClick={handleSavePreset}
                    >
                      {t("Save")}
                    </button>
                  </div>
                ) : (
                  <button
                    type="button"
                    role="menuitem"
                    className="csm-preset-item is-accent"
                    data-testid="csm-preset-save-btn"
                    onClick={() => setSavingPreset(true)}
                  >
                    <Plus size={12} aria-hidden="true" />
                    <span>{t("Save as preset…")}</span>
                  </button>
                )}
                <button
                  type="button"
                  role="menuitem"
                  className="csm-preset-item"
                  data-testid="csm-preset-reset"
                  onClick={() => {
                    setDraft(cloneChartAppearance(DEFAULT_CHART_APPEARANCE));
                    setPresetMenuOpen(false);
                  }}
                >
                  <RotateCcw size={12} aria-hidden="true" />
                  <span>{t("Apply defaults")}</span>
                </button>
              </div>
            )}
          </div>

          <div className="csm-footer-actions">
            <button
              type="button"
              className="csm-btn-ghost"
              data-testid="csm-cancel-btn"
              onClick={handleCancel}
            >
              {t("Cancel")}
            </button>
            <button
              type="button"
              className="csm-btn-primary"
              data-testid="csm-apply-btn"
              onClick={handleApply}
            >
              {t("Apply")}
            </button>
          </div>
        </footer>
      </div>
    </Dialog>
  );
}
