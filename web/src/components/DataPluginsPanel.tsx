import { useCallback, useEffect, useMemo, useState } from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { Copy, Database, Plus, RefreshCw, Trash2 } from "../icons";
import {
  addCustomDataPlugin,
  deleteCustomDataPlugin,
  fetchDataPlugins,
  testDataPlugin,
  updateDataPlugin,
  type DataPluginView,
  type DataPluginsSummary,
  type PluginCategory,
} from "../data-plugins";
import {
  fetchRecorderStatus,
  pruneRecorder,
  updateRecorderConfig,
  type RecorderConfig,
  type RecorderStatus,
} from "../market-data";
import { ToggleSwitch } from "./shared";
import { StepUpModal } from "./wallets/StepUpModal";
import { useWalletStepUp } from "./wallets/useWalletStepUp";

const RECORDER_SYMBOL_PRESETS = [
  { venue: "hyperliquid", symbol: "BTC", base: "BTC", label: "HL BTC" },
  { venue: "hyperliquid", symbol: "ETH", base: "ETH", label: "HL ETH" },
  { venue: "hyperliquid", symbol: "SOL", base: "SOL", label: "HL SOL" },
] as const;

const HIDDEN_EXCHANGE_FEEDS = new Set([
  "binance",
  "bybit",
  "okx",
  "kraken",
  "coinbase",
  "deribit",
  "lighter",
  "alpaca",
  "ibkr",
]);

function formatDiskBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 MB";
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

const CATEGORIES: { id: PluginCategory; label: string }[] = [
  { id: "exchanges", label: "Exchanges" },
  { id: "news", label: "News" },
  { id: "predictions", label: "Predictions" },
];

export function DataPluginsPanel() {
  const { t } = useUI();
  const core = useCore();

  const [category, setCategory] = useState<PluginCategory>("exchanges");
  const [plugins, setPlugins] = useState<DataPluginView[]>([]);
  const [summary, setSummary] = useState<DataPluginsSummary>({
    activeTotal: 0,
    activeExchanges: 0,
    activeNews: 0,
    activePredictions: 0,
    activeRpcs: 0,
  });
  const [selectedId, setSelectedId] = useState<string>("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  // Editable fields for the selected plugin
  const [editEndpoint, setEditEndpoint] = useState("");
  const [editApiKey, setEditApiKey] = useState("");
  const [editApiSecret, setEditApiSecret] = useState("");
  const [addingCustom, setAddingCustom] = useState(false);
  const [customName, setCustomName] = useState("");
  const [customEndpoint, setCustomEndpoint] = useState("");
  const [recorder, setRecorder] = useState<RecorderStatus | null>(null);
  const [recorderBusy, setRecorderBusy] = useState(false);

  const stepUp = useWalletStepUp({
    core,
    setBusy,
    setError,
    t,
  });

  const load = useCallback(async () => {
    if (core.mode !== "ready") return;
    setError("");
    try {
      const [res, rec] = await Promise.all([
        fetchDataPlugins(core),
        fetchRecorderStatus(core).catch(() => null),
      ]);
      setPlugins(res.plugins ?? []);
      if (res.summary) setSummary(res.summary);
      if (rec) setRecorder(rec);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load plugins");
    }
  }, [core.mode, core.request]);

  async function saveRecorder(nextCfg: RecorderConfig) {
    if (core.mode !== "ready") return;
    setRecorderBusy(true);
    setError("");
    setNotice("");
    try {
      const updated = await updateRecorderConfig(core, nextCfg);
      setRecorder(updated);
      setNotice(t("Saved"));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Recorder update failed");
    } finally {
      setRecorderBusy(false);
    }
  }

  async function onPruneRecorder() {
    if (core.mode !== "ready") return;
    setRecorderBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await pruneRecorder(core);
      setRecorder(res.status);
      setNotice(`${t("Partitions")}: -${res.removed}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Prune failed");
    } finally {
      setRecorderBusy(false);
    }
  }

  function toggleRecorderPreset(preset: {
    venue: string;
    symbol: string;
    base: string;
  }) {
    if (!recorder) return;
    const exists = recorder.config.symbols.some(
      (s) => s.venue === preset.venue && s.symbol === preset.symbol,
    );
    const symbols = exists
      ? recorder.config.symbols.filter(
          (s) => !(s.venue === preset.venue && s.symbol === preset.symbol),
        )
      : [...recorder.config.symbols, preset];
    void saveRecorder({ ...recorder.config, symbols });
  }

  useEffect(() => {
    void load();
  }, [load]);

  const categoryPlugins = useMemo(
    () =>
      plugins.filter((p) => {
        if (p.category !== category) return false;
        if (
          category === "exchanges" &&
          p.builtIn &&
          HIDDEN_EXCHANGE_FEEDS.has(p.id.toLowerCase())
        ) {
          return false;
        }
        return true;
      }),
    [plugins, category],
  );

  const activePlugin =
    categoryPlugins.find((p) => p.id === selectedId) ??
    categoryPlugins[0] ??
    null;

  useEffect(() => {
    setEditEndpoint(activePlugin?.endpoint ?? "");
    setEditApiKey("");
    setEditApiSecret("");
  }, [activePlugin?.id, activePlugin?.endpoint]);

  async function onToggle(p: DataPluginView, nextEnabled: boolean) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const updated = await updateDataPlugin(core, p.id, {
        enabled: nextEnabled,
        dataFeedEnabled: nextEnabled && p.supportsFeed,
      });
      setPlugins((cur) => cur.map((x) => (x.id === p.id ? updated : x)));
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Update failed");
    } finally {
      setBusy(false);
    }
  }

  async function onSaveDetail(e: React.FormEvent) {
    e.preventDefault();
    if (!activePlugin) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const patch: Record<string, unknown> = {
        endpoint: editEndpoint.trim(),
      };
      if (editApiKey.trim()) patch.apiKey = editApiKey.trim();
      if (editApiSecret.trim()) patch.apiSecret = editApiSecret.trim();
      await stepUp.runWithStepUp("data-plugin", "*", async (stepUpToken) => {
        const updated = await updateDataPlugin(
          core,
          activePlugin.id,
          patch,
          stepUpToken,
        );
        setPlugins((cur) =>
          cur.map((x) => (x.id === activePlugin.id ? updated : x)),
        );
        setEditApiKey("");
        setEditApiSecret("");
        setNotice(t("Saved"));
        await load();
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Save failed");
    } finally {
      setBusy(false);
    }
  }

  async function onTest(id: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const updated = await testDataPlugin(core, id);
      setPlugins((cur) => cur.map((x) => (x.id === id ? updated : x)));
      setNotice(
        updated.lastStatus === "ready"
          ? `${t("Ready")} (${updated.lastLatencyMs ?? 0}ms)`
          : updated.lastError || t("Error"),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Probe failed");
    } finally {
      setBusy(false);
    }
  }

  async function onAddCustom(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const created = await addCustomDataPlugin(core, {
        name: customName.trim(),
        category: category === "predictions" ? "news" : category,
        endpoint: customEndpoint.trim(),
        enabled: true,
      });
      setCustomName("");
      setCustomEndpoint("");
      setAddingCustom(false);
      setSelectedId(created.id);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Add custom failed");
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteCustom(id: string) {
    setBusy(true);
    setError("");
    try {
      await deleteCustomDataPlugin(core, id);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Delete failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="data-plugins-panel">
      <div className="settings-modal-row">
        <div className="appearance-segmented" role="tablist">
          {CATEGORIES.map((c) => {
            const count =
              c.id === "exchanges"
                ? categoryPlugins.length > 0 && category === "exchanges"
                  ? categoryPlugins.filter((p) => p.enabled).length
                  : plugins.filter(
                      (p) =>
                        p.category === "exchanges" &&
                        p.enabled &&
                        (!p.builtIn ||
                          !HIDDEN_EXCHANGE_FEEDS.has(p.id.toLowerCase())),
                    ).length
                : c.id === "news"
                  ? summary.activeNews
                  : summary.activePredictions;
            return (
              <button
                key={c.id}
                type="button"
                role="tab"
                aria-selected={category === c.id}
                className={category === c.id ? "active" : undefined}
                onClick={() => {
                  setCategory(c.id);
                  setSelectedId("");
                  setAddingCustom(false);
                }}
              >
                {t(c.label)} {count > 0 ? `(${count})` : ""}
              </button>
            );
          })}
        </div>
        <div className="agent-actions">
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh")}
            onClick={() => void load()}
            disabled={busy}
          >
            <RefreshCw size={14} className={busy ? "spin" : ""} />
          </button>
          <button
            type="button"
            className="secondary"
            onClick={() => setAddingCustom((v) => !v)}
          >
            <Plus size={14} aria-hidden="true" />
            <span>{t("Add source")}</span>
          </button>
        </div>
      </div>

      {error && <p role="alert">{error}</p>}
      {notice && (
        <p className="subtle" role="status">
          {notice}
        </p>
      )}

      {addingCustom && (
        <form
          className="settings-modal-card"
          onSubmit={(e) => void onAddCustom(e)}
        >
          <div className="settings-modal-row">
            <strong>{t("Add custom source")}</strong>
          </div>
          <div className="agent-form-grid">
            <label>
              {t("Name")}
              <input
                value={customName}
                onChange={(e) => setCustomName(e.target.value)}
                required
                placeholder="Helius Mainnet / Custom RSS"
              />
            </label>
            <label>
              {t("Endpoint URL")}
              <input
                value={customEndpoint}
                onChange={(e) => setCustomEndpoint(e.target.value)}
                required
                placeholder="https://..."
              />
            </label>
          </div>
          <div className="agent-actions">
            <button type="submit" className="primary" disabled={busy}>
              {t("Add")}
            </button>
            <button
              type="button"
              className="secondary"
              onClick={() => setAddingCustom(false)}
            >
              {t("Cancel")}
            </button>
          </div>
        </form>
      )}

      <div className="settings-providers-grid">
        <div className="settings-providers-list">
          {categoryPlugins.map((p) => (
            <div
              key={p.id}
              className="settings-provider-row"
              data-active={activePlugin?.id === p.id}
              data-disabled={!p.enabled ? "true" : undefined}
            >
              <button
                type="button"
                className="settings-provider-select"
                onClick={() => setSelectedId(p.id)}
              >
                <span
                  className="cli-status-dot"
                  data-state={
                    !p.enabled
                      ? "disabled"
                      : p.lastStatus === "error"
                        ? "error"
                        : "ready"
                  }
                  aria-hidden="true"
                />
                <span className="settings-provider-meta">
                  <strong>{p.name}</strong>
                  <small>
                    {p.enabled ? t("Active") : t("Disabled")}
                    {p.tradingEnabled ? ` · ${t("Trade")}` : ""}
                    {p.hasApiKey ? ` · ${t("Key")}` : ""}
                  </small>
                </span>
              </button>
              <ToggleSwitch
                checked={p.enabled}
                disabled={busy}
                hideLabel
                label={`${t("Enable")} ${p.name}`}
                onChange={(checked) => void onToggle(p, checked)}
              />
            </div>
          ))}
        </div>

        <div className="settings-providers-detail">
          {activePlugin ? (
            <form
              onSubmit={(e) => void onSaveDetail(e)}
              className="data-plugin-detail-form"
            >
              <div className="settings-modal-row">
                <strong>{activePlugin.name}</strong>
                <span
                  className="provider-model-pill"
                  data-state={activePlugin.enabled ? "ready" : "stale"}
                >
                  {activePlugin.enabled ? t("Active") : t("Disabled")}
                </span>
              </div>

              {activePlugin.supportsFeed && (
                <div className="settings-modal-row">
                  <span>{t("Data Feed")}</span>
                  <ToggleSwitch
                    checked={activePlugin.dataFeedEnabled}
                    disabled={busy}
                    hideLabel
                    label={`${t("Data Feed")} ${activePlugin.name}`}
                    onChange={(v) =>
                      void updateDataPlugin(core, activePlugin.id, {
                        dataFeedEnabled: v,
                      }).then(() => load())
                    }
                  />
                </div>
              )}

              {activePlugin.supportsTrading && (
                <div className="settings-modal-row">
                  <span>{t("Trading API")}</span>
                  <ToggleSwitch
                    checked={activePlugin.tradingEnabled}
                    disabled={busy}
                    hideLabel
                    label={`${t("Trading API")} ${activePlugin.name}`}
                    onChange={(v) => {
                      setBusy(true);
                      setError("");
                      void stepUp
                        .runWithStepUp(
                          "data-plugin",
                          "*",
                          async (stepUpToken) => {
                            await updateDataPlugin(
                              core,
                              activePlugin.id,
                              { tradingEnabled: v },
                              stepUpToken,
                            );
                            await load();
                          },
                        )
                        .catch((err) =>
                          setError(
                            err instanceof Error
                              ? err.message
                              : "Update failed",
                          ),
                        )
                        .finally(() => setBusy(false));
                    }}
                  />
                </div>
              )}

              {activePlugin.category === "exchanges" && (
                <div className="settings-modal-row">
                  <span>{t("Default Chart Source")}</span>
                  <ToggleSwitch
                    checked={Boolean(activePlugin.defaultChart)}
                    disabled={busy}
                    hideLabel
                    label={`${t("Default Chart Source")} ${activePlugin.name}`}
                    onChange={(v) =>
                      void updateDataPlugin(core, activePlugin.id, {
                        defaultChart: v,
                      }).then(() => load())
                    }
                  />
                </div>
              )}

              <label>
                {t("Endpoint")}
                <input
                  value={editEndpoint}
                  onChange={(e) => setEditEndpoint(e.target.value)}
                  placeholder="https://..."
                />
              </label>

              <label>
                {t("API Key")}
                <input
                  type="password"
                  autoComplete="off"
                  value={editApiKey}
                  onChange={(e) => setEditApiKey(e.target.value)}
                  placeholder={
                    activePlugin.hasApiKey
                      ? activePlugin.maskedApiKey || "Configured"
                      : t("Optional")
                  }
                />
              </label>

              {activePlugin.supportsTrading &&
                activePlugin.category === "exchanges" && (
                  <label>
                    {t("API Secret")}
                    <input
                      type="password"
                      autoComplete="off"
                      value={editApiSecret}
                      onChange={(e) => setEditApiSecret(e.target.value)}
                      placeholder={
                        activePlugin.hasApiSecret ? "Configured" : t("Optional")
                      }
                    />
                  </label>
                )}

              <div className="agent-actions">
                <button type="submit" className="primary" disabled={busy}>
                  {t("Save")}
                </button>
                <button
                  type="button"
                  className="secondary"
                  disabled={busy || !activePlugin.endpoint}
                  onClick={() => void onTest(activePlugin.id)}
                >
                  {t("Test")}
                </button>
                {activePlugin.custom && (
                  <button
                    type="button"
                    className="secondary"
                    disabled={busy}
                    onClick={() => void onDeleteCustom(activePlugin.id)}
                  >
                    <Trash2 size={14} aria-hidden="true" />
                    <span>{t("Remove")}</span>
                  </button>
                )}
              </div>
            </form>
          ) : (
            <p className="subtle">{t("Select a plugin")}</p>
          )}
        </div>
      </div>

      {recorder && (
        <section
          className="settings-modal-card recorder-panel"
          data-testid="market-recorder-card"
        >
          <div className="settings-modal-row">
            <div className="recorder-title-row">
              <Database size={15} aria-hidden="true" />
              <strong>{t("Perp Data Archiver")}</strong>
              <span
                className={`trade-source-pill ${recorder.running ? "is-ok" : ""}`}
              >
                {recorder.running ? t("Running") : t("Stopped")}
              </span>
            </div>
            <div className="agent-actions">
              <button
                type="button"
                className="secondary"
                disabled={recorderBusy}
                onClick={() => void onPruneRecorder()}
              >
                {t("Prune now")}
              </button>
              <ToggleSwitch
                checked={recorder.config.enabled}
                disabled={recorderBusy}
                label={t("Record 24/7")}
                onChange={(checked) =>
                  void saveRecorder({ ...recorder.config, enabled: checked })
                }
              />
            </div>
          </div>

          <div className="recorder-stats-grid">
            <div className="recorder-stat">
              <small>{t("Partitions")}</small>
              <strong className="mono">{recorder.partitionsCount}</strong>
            </div>
            <div className="recorder-stat">
              <small>{t("Disk")}</small>
              <strong className="mono">
                {formatDiskBytes(recorder.diskUsageBytes)}
              </strong>
            </div>
            <div className="recorder-stat">
              <small>{t("Trades")}</small>
              <strong className="mono">
                {recorder.totalTrades.toLocaleString()}
              </strong>
            </div>
            <div className="recorder-stat">
              <small>{t("L2 Book")}</small>
              <strong className="mono">
                {recorder.totalSnapshots.toLocaleString()}
              </strong>
            </div>
            <div className="recorder-stat">
              <small>{t("Derivatives")}</small>
              <strong className="mono">
                {recorder.totalDerivatives.toLocaleString()}
              </strong>
            </div>
            <div className="recorder-stat">
              <small>{t("Liquidations")}</small>
              <strong className="mono">
                {recorder.totalLiquidations.toLocaleString()}
              </strong>
            </div>
          </div>

          <div className="recorder-chips">
            {RECORDER_SYMBOL_PRESETS.map((preset) => {
              const selected = recorder.config.symbols.some(
                (s) => s.venue === preset.venue && s.symbol === preset.symbol,
              );
              return (
                <button
                  key={`${preset.venue}:${preset.symbol}`}
                  type="button"
                  disabled={recorderBusy}
                  className={`recorder-chip ${selected ? "is-selected" : ""}`}
                  onClick={() => toggleRecorderPreset(preset)}
                >
                  {preset.label}
                </button>
              );
            })}
          </div>

          <div className="recorder-toggles-row">
            {(
              [
                ["recordTrades", "Trades"],
                ["recordOrderbook", "L2 Book"],
                ["recordDerivatives", "Derivatives"],
                ["recordLiquidations", "Liquidations"],
              ] as const
            ).map(([field, label]) => (
              <label key={field} className="recorder-check">
                <input
                  type="checkbox"
                  checked={recorder.config[field]}
                  disabled={recorderBusy}
                  onChange={(e) =>
                    void saveRecorder({
                      ...recorder.config,
                      [field]: e.target.checked,
                    })
                  }
                />
                <span>{t(label)}</span>
              </label>
            ))}
          </div>

          <div className="recorder-limits-grid">
            <label>
              {t("Snapshot (s)")}
              <input
                type="number"
                min={1}
                max={300}
                value={recorder.config.snapshotIntervalSec}
                disabled={recorderBusy}
                onChange={(e) => {
                  const v = Math.max(
                    1,
                    Math.min(300, Number(e.target.value) || 5),
                  );
                  setRecorder({
                    ...recorder,
                    config: { ...recorder.config, snapshotIntervalSec: v },
                  });
                }}
                onBlur={() => void saveRecorder(recorder.config)}
              />
            </label>
            <label>
              {t("Retention (days)")}
              <input
                type="number"
                min={1}
                max={365}
                value={recorder.config.retentionDays}
                disabled={recorderBusy}
                onChange={(e) => {
                  const v = Math.max(
                    1,
                    Math.min(365, Number(e.target.value) || 14),
                  );
                  setRecorder({
                    ...recorder,
                    config: { ...recorder.config, retentionDays: v },
                  });
                }}
                onBlur={() => void saveRecorder(recorder.config)}
              />
            </label>
            <label>
              {t("Max disk (MB)")}
              <input
                type="number"
                min={16}
                max={32768}
                value={recorder.config.maxDiskMb}
                disabled={recorderBusy}
                onChange={(e) => {
                  const v = Math.max(
                    16,
                    Math.min(32768, Number(e.target.value) || 512),
                  );
                  setRecorder({
                    ...recorder,
                    config: { ...recorder.config, maxDiskMb: v },
                  });
                }}
                onBlur={() => void saveRecorder(recorder.config)}
              />
            </label>
          </div>

          <div className="recorder-api-row">
            <span className="subtle">{t("Local API")}</span>
            <button
              type="button"
              className="recorder-api-chip mono"
              onClick={() => {
                void navigator.clipboard?.writeText("/llms.txt");
                setNotice("/llms.txt");
              }}
            >
              <span>/llms.txt</span>
              <Copy size={11} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="recorder-api-chip mono"
              onClick={() => {
                void navigator.clipboard?.writeText(
                  "/api/v1/market/points?dataset=composite&base=BTC&format=ndjson",
                );
                setNotice("/api/v1/market/points");
              }}
            >
              <span>/api/v1/market/points</span>
              <Copy size={11} aria-hidden="true" />
            </button>
          </div>
        </section>
      )}
      <StepUpModal
        mode={stepUp.stepUpMode}
        busy={busy}
        passkeyEnabled={false}
        securityPosture={null}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        error={stepUp.stepUpError}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        onPasswordChange={stepUp.setStepUpPassword}
        onConfirmPasswordChange={stepUp.setStepUpPasswordConfirm}
        onSubmit={stepUp.handleSubmitStepUp}
        onSubmitPasskey={() => void stepUp.handleSubmitPasskeyStepUp()}
        onClose={stepUp.closeStepUpModal}
        t={t}
      />
    </div>
  );
}
