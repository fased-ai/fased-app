import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  CandlestickChart,
  Check,
  Download,
  Eye,
  Play,
  Plus,
  Search,
  Trash2,
  Upload,
} from "../../icons";
import { Dialog } from "../shared";
import {
  deleteLabScript,
  evaluateLabIndicator,
  listLabScripts,
  saveLabScript,
  slugifyScriptId,
  type EvalIndicatorResult,
  type LabScript,
} from "../../quantlab-desk";
import { venueDisplayName } from "../../market-data";
import {
  HubInspectModal,
  HubRegistryBar,
  HubTrustPill,
} from "./HubRegistryControls";
import { FasedScriptEditor } from "./FasedScriptEditor";
import {
  buildPlotPolyline,
  exportScriptToHub,
  installHubPackage,
  isIndicatorHubPackage,
  isIndicatorScript,
  isLocalCollisionError,
  listHubPackages,
  listHubSources,
  MAX_SCRIPT_IMPORT_BYTES,
  parseScriptBundle,
  serializeScriptBundle,
  type HubInstallPin,
  type HubPackage,
  type HubSource,
} from "../../hub-library";

const INDICATOR_VENUES = [
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "dex",
  "yahoo",
  "bybit",
  "okx",
  "coinbase",
  "deribit",
  "fred",
  "custom",
] as const;

const DEFAULT_INDICATOR_SOURCE = `const fast = input("fast", 9, 4, 24, 3);
const slow = input("slow", 21, 14, 55, 5);

const fastLine = ema(close, fast);
const slowLine = ema(close, slow);

plot("Fast Line", fastLine, "accent", "overlay");
plot("Slow Line", slowLine, "warn", "overlay");`;

const AST_SNIPPETS: readonly { label: string; snippet: string }[] = [
  { label: "sma", snippet: "sma(close, 20)" },
  { label: "ema", snippet: "ema(close, 21)" },
  { label: "hma", snippet: "hma(close, 21)" },
  { label: "supertrend", snippet: "supertrend(10, 3.0)" },
  { label: "rsi", snippet: "rsi(close, 14)" },
  { label: "adx", snippet: "adx(14)" },
  { label: "stochK", snippet: "stochK(14)" },
  { label: "mfi", snippet: "mfi(14)" },
  { label: "atr", snippet: "atr(14)" },
  { label: "vwap", snippet: "vwap()" },
  { label: "cvd", snippet: "cvd" },
  { label: "delta", snippet: "delta" },
  { label: "bbUpper", snippet: "bbUpper(close, 20, 2.0)" },
  { label: "bbLower", snippet: "bbLower(close, 20, 2.0)" },
  { label: "macdHist", snippet: "macdHist(close, 12, 26, 9)" },
  { label: "zscore", snippet: "zscore(close, 20)" },
  { label: "stddev", snippet: "stddev(close, 20)" },
  { label: "crossover", snippet: "crossover(a, b)" },
  { label: "crossunder", snippet: "crossunder(a, b)" },
  { label: "close[1]", snippet: "close[1]" },
  { label: "pivothigh", snippet: "pivothigh(high, 3, 2)" },
  { label: "pivotlow", snippet: "pivotlow(low, 3, 2)" },
  { label: "htf", snippet: 'htf("4h", ema(close, 21))' },
  {
    label: "var",
    snippet: "var state = 0;\nstate = close > close[1] ? state[1] + 1 : 0;",
  },
  {
    label: "for",
    snippet: "for (let i = 0; i < 5; i += 1) {\n  // loop step\n}",
  },
  { label: "fn", snippet: "fn mid(a, b) {\n  return (a + b) / 2;\n}" },
  { label: "input", snippet: 'const len = input("len", 14, 5, 50, 1);' },
  {
    label: "plot",
    snippet: 'plot("Line", series, "accent", "overlay");',
  },
  { label: "signal", snippet: 'signal("long", cond);' },
];

function toneColorVar(tone: string): string {
  switch (tone) {
    case "ok":
      return "var(--wt-ok)";
    case "warn":
      return "var(--wt-warn)";
    case "danger":
      return "var(--wt-danger)";
    case "muted":
      return "var(--wt-text-2)";
    default:
      return "var(--wt-coral)";
  }
}

export function TradeIndicatorsTab({
  defaultVenue,
  defaultSymbol,
  defaultInterval,
  onScriptsChanged,
  onPlotOnChart,
}: {
  defaultVenue: string;
  defaultSymbol: string;
  defaultInterval: string;
  onScriptsChanged?: (scripts: LabScript[]) => void;
  onPlotOnChart: (
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
  ) => void;
}) {
  const core = useCore();
  const { t } = useUI();

  const [railMode, setRailMode] = useState<"library" | "hub">("library");
  const [searchQuery, setSearchQuery] = useState("");
  const [scripts, setScripts] = useState<LabScript[]>([]);
  const [hubPackages, setHubPackages] = useState<HubPackage[]>([]);
  const [hubSources, setHubSources] = useState<HubSource[]>([]);
  const [lastPublishedPkg, setLastPublishedPkg] = useState<HubPackage | null>(
    null,
  );
  const [inspectHubPkg, setInspectHubPkg] = useState<HubPackage | null>(null);

  const [selectedScriptId, setSelectedScriptId] = useState("");
  const [scriptIdInput, setScriptIdInput] = useState("custom-vwap-bands");
  const [scriptNameInput, setScriptNameInput] = useState("Custom Indicator");
  const [scriptDescInput, setScriptDescInput] = useState("");
  const [scriptSourceInput, setScriptSourceInput] = useState(
    DEFAULT_INDICATOR_SOURCE,
  );

  const [venue, setVenue] = useState(defaultVenue || "hyperliquid");
  const [symbol, setSymbol] = useState(defaultSymbol || "BTC");
  const [interval, setInterval] = useState(defaultInterval || "1h");
  const [evalLimit, setEvalLimit] = useState(500);
  const [paramOverrides, setParamOverrides] = useState<Record<string, number>>(
    {},
  );
  const [evalResult, setEvalResult] = useState<EvalIndicatorResult | null>(
    null,
  );

  const [importOpen, setImportOpen] = useState(false);
  const [importRaw, setImportRaw] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const coreRef = useRef(core);
  coreRef.current = core;
  const selectedScriptIdRef = useRef(selectedScriptId);
  selectedScriptIdRef.current = selectedScriptId;
  const onScriptsChangedRef = useRef(onScriptsChanged);
  onScriptsChangedRef.current = onScriptsChanged;

  const selectIndicator = useCallback((s: LabScript) => {
    setSelectedScriptId(s.id);
    setScriptIdInput(s.id);
    setScriptNameInput(s.name);
    setScriptDescInput(s.description || "");
    setScriptSourceInput(s.source);
    setParamOverrides({});
  }, []);

  const loadData = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      const [scRes, hubRes, srcRes] = await Promise.all([
        listLabScripts(curCore),
        listHubPackages(curCore).catch(() => ({
          wenHeld: true,
          satStatus: "deferred_wen_hold",
          packages: [] as HubPackage[],
          fixtureMode: false,
        })),
        listHubSources(curCore).catch(() => ({
          sources: [] as HubSource[],
          count: 0,
        })),
      ]);
      const allScripts = scRes.scripts ?? [];
      setScripts(allScripts);
      onScriptsChangedRef.current?.(allScripts);
      setHubPackages(hubRes.packages ?? []);
      setHubSources(srcRes.sources ?? []);
      const indicators = allScripts.filter(isIndicatorScript);
      if (indicators.length > 0 && !selectedScriptIdRef.current) {
        selectIndicator(
          indicators.find((s) => s.id === "ind-ma-ribbon") ?? indicators[0],
        );
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load indicators"),
      );
    }
  }, [core.mode, selectIndicator, t]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const indicatorScripts = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return scripts
      .filter(isIndicatorScript)
      .filter(
        (s) =>
          !q ||
          s.name.toLowerCase().includes(q) ||
          s.id.toLowerCase().includes(q) ||
          (s.description || "").toLowerCase().includes(q),
      );
  }, [scripts, searchQuery]);

  const indicatorHubPackages = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return hubPackages
      .filter(isIndicatorHubPackage)
      .filter(
        (p) =>
          !q ||
          p.name.toLowerCase().includes(q) ||
          p.id.toLowerCase().includes(q) ||
          (p.description || "").toLowerCase().includes(q),
      );
  }, [hubPackages, searchQuery]);

  const activeScriptRecord = useMemo(
    () => scripts.find((s) => s.id === selectedScriptId) ?? null,
    [scripts, selectedScriptId],
  );

  async function saveCurrentIndicator(): Promise<LabScript | null> {
    if (core.mode !== "ready") return null;
    const saved = await saveLabScript(core, {
      id: slugifyScriptId(scriptIdInput || scriptNameInput),
      name: scriptNameInput.trim() || "Custom Indicator",
      category: "indicator",
      description: scriptDescInput.trim(),
      source: scriptSourceInput,
    });
    await loadData();
    selectIndicator(saved);
    return saved;
  }

  async function onSave() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const saved = await saveCurrentIndicator();
      if (saved) setNotice(`${t("Saved")}: ${saved.name}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save script"));
    } finally {
      setBusy(false);
    }
  }

  async function onDelete(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await deleteLabScript(core, id);
      if (selectedScriptId === id) setSelectedScriptId("");
      await loadData();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to delete script"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onEvaluate(overrideParams?: Record<string, number>) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      const res = await evaluateLabIndicator(core, {
        source: scriptSourceInput,
        venue,
        symbol,
        interval,
        limit: evalLimit,
        params: overrideParams ?? paramOverrides,
      });
      setEvalResult(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to evaluate indicator"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onPublishHub() {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      let targetId = selectedScriptId;
      const dirtyCustom =
        !activeScriptRecord ||
        (!activeScriptRecord.builtIn &&
          (activeScriptRecord.source !== scriptSourceInput ||
            activeScriptRecord.name !== scriptNameInput));
      if (!targetId || dirtyCustom) {
        const saved = await saveCurrentIndicator();
        if (saved) targetId = saved.id;
      }
      if (!targetId) {
        throw new Error(t("Save script"));
      }
      const pkg = await exportScriptToHub(core, {
        scriptId: targetId,
        description: scriptDescInput.trim() || undefined,
        category: "indicator",
      });
      setLastPublishedPkg(pkg);
      await loadData();
      setNotice(`${t("Published to Hub")}: ${pkg.id}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to publish to Hub"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onInstallHub(pkgId: string, pin?: HubInstallPin) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    setNotice("");
    const matched = hubPackages.find((p) => p.id === pkgId) ?? null;
    try {
      const pkg = await installHubPackage(core, pkgId, {
        version: pin?.version ?? matched?.version,
        payloadSha256: pin?.payloadSha256 ?? matched?.payloadSha256,
        overwriteConfirm: pin?.overwriteConfirm,
        installAsCopy: pin?.installAsCopy,
      });
      await loadData();
      setRailMode("library");
      const scriptId = pkg.deployedId ?? pkg.id;
      setSelectedScriptId(scriptId);
      setScriptIdInput(scriptId);
      setScriptNameInput(pkg.name);
      setScriptDescInput(pkg.description || "");
      setScriptSourceInput(pkg.payload);
      setNotice(`${t("Installed")}: ${pkg.name}`);
    } catch (err) {
      if (isLocalCollisionError(err) && matched && !inspectHubPkg) {
        setInspectHubPkg(matched);
      }
      setError(
        err instanceof Error ? err.message : t("Failed to install package"),
      );
      if (inspectHubPkg) {
        throw err;
      }
    } finally {
      setBusy(false);
    }
  }

  function handleExportJson() {
    const content = serializeScriptBundle({
      id: scriptIdInput || scriptNameInput,
      name: scriptNameInput,
      category: "indicator",
      description: scriptDescInput,
      source: scriptSourceInput,
    });
    const blob = new Blob([content], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${slugifyScriptId(scriptIdInput || scriptNameInput)}.fasedscript.json`;
    a.click();
    URL.revokeObjectURL(url);
  }

  function handleImportFile(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (file.size > MAX_SCRIPT_IMPORT_BYTES) {
      setError("Script bundle exceeds 64 KiB limit");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") setImportRaw(reader.result);
    };
    reader.readAsText(file);
  }

  function applyImport() {
    setError("");
    try {
      const parsed = parseScriptBundle(importRaw);
      setSelectedScriptId("");
      setScriptIdInput(parsed.id);
      setScriptNameInput(parsed.name);
      setScriptDescInput(parsed.description);
      setScriptSourceInput(parsed.source);
      setImportOpen(false);
      setImportRaw("");
      setNotice(`${t("Imported")}: ${parsed.name}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Invalid JSON bundle"));
    }
  }

  async function handlePlotOnChart() {
    setError("");
    let targetId = selectedScriptId;
    if (!targetId && core.mode === "ready") {
      try {
        setBusy(true);
        const saved = await saveCurrentIndicator();
        if (saved) targetId = saved.id;
      } catch (err) {
        setError(
          err instanceof Error ? err.message : t("Failed to save script"),
        );
        return;
      } finally {
        setBusy(false);
      }
    }
    onPlotOnChart(
      venue,
      symbol,
      interval,
      targetId || slugifyScriptId(scriptIdInput || scriptNameInput),
    );
  }

  return (
    <div className="trd-subview-wrap">
      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}
      {notice && !error && (
        <div className="trd-banner-notice" role="status">
          {notice}
        </div>
      )}

      <div className="trd-strat-shell">
        <aside className="trd-pane-card trd-strat-rail">
          <div className="trd-pane-head">
            <div className="trd-pane-title-row">
              <h2>{t("Indicators")}</h2>
              <span className="f-tab-count mono">
                {railMode === "library"
                  ? indicatorScripts.length
                  : indicatorHubPackages.length}
              </span>
            </div>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="icon-button"
                aria-label={t("Import JSON")}
                title={t("Import JSON")}
                onClick={() => setImportOpen(true)}
              >
                <Upload size={14} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="icon-button"
                aria-label={t("New indicator")}
                title={t("New indicator")}
                disabled={busy}
                onClick={() => {
                  setRailMode("library");
                  setSelectedScriptId("");
                  setScriptIdInput("custom-indicator");
                  setScriptNameInput("Custom Indicator");
                  setScriptDescInput("");
                  setScriptSourceInput(DEFAULT_INDICATOR_SOURCE);
                  setParamOverrides({});
                }}
              >
                <Plus size={14} aria-hidden="true" />
              </button>
            </div>
          </div>

          <div
            className="trd-seg-tabs"
            role="group"
            aria-label={t("Indicators")}
          >
            <button
              type="button"
              data-testid="ind-mode-library"
              aria-pressed={railMode === "library"}
              className={railMode === "library" ? "is-selected" : ""}
              onClick={() => setRailMode("library")}
            >
              {t("Library")}
            </button>
            <button
              type="button"
              data-testid="ind-mode-hub"
              aria-pressed={railMode === "hub"}
              className={railMode === "hub" ? "is-selected" : ""}
              onClick={() => setRailMode("hub")}
            >
              {t("Hub")}
            </button>
          </div>

          <div className="trd-search-row">
            <Search size={13} aria-hidden="true" className="subtle" />
            <input
              type="search"
              aria-label={t("Search indicators")}
              placeholder={t("Search indicators")}
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
            />
          </div>

          {railMode === "library" ? (
            <div className="trd-scroll-list">
              {indicatorScripts.map((s) => (
                <div
                  key={s.id}
                  className={`trd-list-row ${selectedScriptId === s.id ? "is-selected" : ""}`}
                >
                  <button
                    type="button"
                    className="trd-row-title lab-row-title"
                    title={s.description || s.name}
                    onClick={() => selectIndicator(s)}
                  >
                    {s.name}
                  </button>
                  <div className="trd-row-meta">
                    <span className="trade-source-pill">
                      {s.builtIn ? t("Built-in") : t("Indicator")}
                    </span>
                    {!s.builtIn && (
                      <button
                        type="button"
                        className="icon-button"
                        aria-label={`${t("Delete")} ${s.name}`}
                        disabled={busy}
                        onClick={() => void onDelete(s.id)}
                      >
                        <Trash2 size={13} aria-hidden="true" />
                      </button>
                    )}
                  </div>
                </div>
              ))}
              {indicatorScripts.length === 0 && (
                <div className="trd-empty-hint subtle">
                  {t("No matching items")}
                </div>
              )}
            </div>
          ) : (
            <div className="trd-scroll-list">
              <HubRegistryBar
                core={core}
                count={indicatorHubPackages.length}
                sources={hubSources}
                busy={busy}
                lastPublished={lastPublishedPkg}
                onSyncComplete={(pkgs) => setHubPackages(pkgs)}
                onSourcesChanged={loadData}
                onBusy={setBusy}
                onError={setError}
                onNotice={setNotice}
              />
              {indicatorHubPackages.map((pkg) => (
                <div key={pkg.id} className="trd-list-row">
                  <button
                    type="button"
                    className="trd-row-title"
                    title={pkg.description || pkg.name}
                    onClick={() => {
                      setSelectedScriptId("");
                      setScriptIdInput(pkg.id);
                      setScriptNameInput(pkg.name);
                      setScriptDescInput(pkg.description || "");
                      setScriptSourceInput(pkg.payload);
                    }}
                  >
                    {pkg.name}
                  </button>
                  <div className="subtle mono trd-pkg-sub">
                    {`${pkg.authorName || pkg.id} · v${pkg.version} · ${pkg.authorPubKeyHex.slice(0, 8)}`}
                  </div>
                  <div className="trd-row-meta">
                    <HubTrustPill pkg={pkg} />
                    <div className="trd-inline-actions">
                      <button
                        type="button"
                        className="icon-button"
                        data-testid={`hub-inspect-btn-${pkg.id}`}
                        title={t("Inspect")}
                        aria-label={`${t("Inspect")} ${pkg.name}`}
                        disabled={busy || core.mode !== "ready"}
                        onClick={() => setInspectHubPkg(pkg)}
                      >
                        <Eye size={13} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        className={
                          pkg.installed ? "trade-mini-btn" : "wt-btn-rose-sm"
                        }
                        disabled={busy || core.mode !== "ready"}
                        onClick={() => void onInstallHub(pkg.id)}
                      >
                        {pkg.installed ? (
                          <>
                            <Check size={12} aria-hidden="true" />
                            <span>{t("Installed")}</span>
                          </>
                        ) : (
                          <span>{t("Install")}</span>
                        )}
                      </button>
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </aside>

        <section className="trd-pane-card trd-strat-editor">
          <div className="trd-pane-head">
            <h2>{t("FasedScript AST")}</h2>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={handleExportJson}
              >
                <Download size={13} aria-hidden="true" />
                <span>{t("Export JSON")}</span>
              </button>
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="ind-publish-hub-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onPublishHub()}
              >
                <Upload size={13} aria-hidden="true" />
                <span>{t("Publish to Hub")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onSave()}
              >
                {t("Save indicator")}
              </button>
            </div>
          </div>

          <div className="trd-field-grid">
            <label className="wt-field">
              <span>{t("Script ID")}</span>
              <input
                aria-label={t("Script ID")}
                value={scriptIdInput}
                onChange={(e) => setScriptIdInput(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Name")}</span>
              <input
                aria-label={t("Name")}
                value={scriptNameInput}
                onChange={(e) => setScriptNameInput(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Description")}</span>
              <input
                aria-label={t("Description")}
                value={scriptDescInput}
                onChange={(e) => setScriptDescInput(e.target.value)}
              />
            </label>
          </div>

          <div className="wt-field trd-code-field">
            <span>{t("Source code")}</span>
            <FasedScriptEditor
              value={scriptSourceInput}
              onChange={setScriptSourceInput}
              ariaLabel={t("Source code")}
              snippets={AST_SNIPPETS}
              errorMessage={error}
              minHeightPx={220}
            />
          </div>
        </section>

        <section className="trd-pane-card trd-strat-validation">
          <div className="trd-pane-head">
            <h2>{t("Live Preview")}</h2>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="ind-evaluate-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onEvaluate()}
              >
                <Play size={13} aria-hidden="true" />
                <span>{t("Evaluate")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="ind-plot-chart-btn"
                disabled={busy}
                onClick={() => void handlePlotOnChart()}
              >
                <CandlestickChart size={13} aria-hidden="true" />
                <span>{t("Plot on chart")}</span>
              </button>
            </div>
          </div>

          <div className="trd-field-grid">
            <label className="wt-field">
              <span>{t("Venue")}</span>
              <select
                aria-label={t("Venue")}
                value={venue}
                onChange={(e) => setVenue(e.target.value)}
              >
                {INDICATOR_VENUES.map((v) => (
                  <option key={v} value={v}>
                    {venueDisplayName(v)}
                  </option>
                ))}
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Symbol")}</span>
              <input
                aria-label={t("Symbol")}
                value={symbol}
                onChange={(e) => setSymbol(e.target.value.toUpperCase())}
              />
            </label>
            <label className="wt-field">
              <span>{t("Interval")}</span>
              <select
                aria-label={t("Interval")}
                value={interval}
                onChange={(e) => setInterval(e.target.value)}
              >
                {["1m", "5m", "15m", "1h", "4h", "1d"].map((iv) => (
                  <option key={iv} value={iv}>
                    {iv}
                  </option>
                ))}
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Bars")}</span>
              <select
                aria-label={t("Bars")}
                data-testid="ind-bars-select"
                value={evalLimit}
                onChange={(e) => setEvalLimit(Number(e.target.value) || 500)}
              >
                {[200, 500, 1000, 2000, 5000].map((n) => (
                  <option key={n} value={n}>
                    {n}
                  </option>
                ))}
              </select>
            </label>
          </div>

          {evalResult && evalResult.inputs.length > 0 && (
            <div className="trd-results-block">
              <span className="trd-section-label">{t("Parameters")}</span>
              <div className="trd-field-grid">
                {evalResult.inputs.map((spec) => {
                  const val =
                    paramOverrides[spec.name] ??
                    evalResult.params[spec.name] ??
                    spec.default;
                  return (
                    <label key={spec.name} className="wt-field">
                      <span>{spec.name}</span>
                      <input
                        type="number"
                        step={spec.step || "any"}
                        min={spec.min}
                        max={spec.max}
                        value={val}
                        onChange={(e) => {
                          const num = Number(e.target.value);
                          if (!Number.isFinite(num)) return;
                          const next = {
                            ...paramOverrides,
                            [spec.name]: num,
                          };
                          setParamOverrides(next);
                        }}
                      />
                    </label>
                  );
                })}
              </div>
            </div>
          )}

          {evalResult ? (
            <div className="trd-results-block">
              <div className="trd-pane-head">
                <span className="trd-section-label">{t("Plot series")}</span>
                <span className="subtle mono">{`${evalResult.barCount} ${t("Bars")}`}</span>
              </div>
              {evalResult.plots.map((pl) => {
                const poly = buildPlotPolyline(pl.values, 360, 72);
                const lastVal = [...pl.values]
                  .reverse()
                  .find((v) => typeof v === "number" && Number.isFinite(v));
                return (
                  <div key={pl.name} className="trd-ind-plot-card">
                    <div className="trd-pane-head">
                      <strong>{pl.name}</strong>
                      <span className="subtle mono">
                        {`${pl.pane} · ${typeof lastVal === "number" ? lastVal.toFixed(4) : "—"}`}
                      </span>
                    </div>
                    {poly && (
                      <div className="trd-chart-frame">
                        <svg
                          data-testid="ind-preview-svg"
                          className="trd-equity-svg"
                          viewBox="0 0 360 72"
                          role="img"
                          aria-label={pl.name}
                        >
                          <polyline
                            fill="none"
                            stroke={toneColorVar(pl.tone)}
                            strokeWidth="2"
                            points={poly}
                          />
                        </svg>
                      </div>
                    )}
                  </div>
                );
              })}
              {evalResult.signals && evalResult.signals.length > 0 && (
                <div className="trd-inline-actions">
                  {evalResult.signals.map((sig) => {
                    const count = sig.bars.filter(Boolean).length;
                    return (
                      <span key={sig.kind} className="trade-source-pill mono">
                        {`${sig.kind.toUpperCase()} · ${count}`}
                      </span>
                    );
                  })}
                </div>
              )}
            </div>
          ) : (
            <div className="trd-empty-hint subtle">
              {t("Run Evaluate to preview AST series output")}
            </div>
          )}
        </section>
      </div>

      {importOpen && (
        <Dialog title={t("Import JSON")} onClose={() => setImportOpen(false)}>
          <div className="trd-import-modal">
            <label className="wt-field">
              <span>{t("JSON file")}</span>
              <input
                type="file"
                accept="application/json,.json"
                onChange={handleImportFile}
              />
            </label>
            <label className="wt-field">
              <span>{t("Bundle JSON")}</span>
              <textarea
                aria-label={t("Bundle JSON")}
                className="trd-code-editor"
                value={importRaw}
                onChange={(e) => setImportRaw(e.target.value)}
              />
            </label>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setImportOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={applyImport}
              >
                {t("Import")}
              </button>
            </div>
          </div>
        </Dialog>
      )}

      <HubInspectModal
        pkg={inspectHubPkg}
        core={core}
        busy={busy}
        onInstall={async (id, _bindings, pin) => {
          await onInstallHub(id, pin);
          setInspectHubPkg(null);
        }}
        onNotice={setNotice}
        onClose={() => setInspectHubPkg(null)}
      />
    </div>
  );
}
