import { fetchRecorderStatus } from "./trade/useChartRecording";
import type { RecorderStatus } from "../market-data";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import {
  Activity,
  AlertTriangle,
  CircleHelp,
  Download,
  ExternalLink,
  Plus,
  RefreshCw,
  RotateCcw,
  Shield,
  Trash2,
  Upload,
  Wrench,
} from "../icons";
import { getApiProviderGuide } from "./shared/api-provider-guides";
import {
  addCustomDataPlugin,
  deleteCustomDataPlugin,
  fetchDataPlugins,
  feedVenue,
  formatWsStateLabel,
  useMarketHealth,
  notifyDataPluginsChanged,
  testDataPlugin,
  updateDataPlugin,
  type DataPluginPatch,
  type DataPluginView,
  healthMetrics,
  type PluginCategory,
} from "../data-plugins";
import {
  downloadStorageExport,
  fetchStorageInventory,
  repairStorageGaps,
  startCoreMarketFeeds,
  type StorageInventory,
  type VenueStorageSummary,
} from "../market-data";
import { ServiceQuotasSection } from "./ServiceQuotasSection";
import { DataStoragePanel } from "./DataStoragePanel";
import { HistoricalUploadModal } from "./trade/HistoricalUploadModal";
import { ToggleSwitch } from "./shared";
import { StepUpModal } from "./wallets/StepUpModal";
import { useWalletStepUp } from "./wallets/useWalletStepUp";
import { NewsDataHubExtras } from "./news/NewsDataHubExtras";

export type DataHubSubTab = "exchanges" | "solana" | "macro" | "storage";

const SUB_TABS: { id: DataHubSubTab; label: string }[] = [
  { id: "exchanges", label: "Exchanges" },
  { id: "solana", label: "Onchain" },
  { id: "macro", label: "News" },
  { id: "storage", label: "History" },
];

const MARKET_STORAGE_VENUES = new Set([
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "okx",
  "coinbase",
  "bybit",
  "kraken",
  "deribit",
  "yahoo",
  "custom",
]);

const ONCHAIN_PLUGIN_QUOTA_IDS: Record<string, string[]> = {
  solana: ["jupiter", "dexscreener"],
  geckoterminal_dex: ["geckoterminal"],
  rugcheck: ["rugcheck"],
  birdeye: ["birdeye"],
  coingecko_pro: ["coingecko_pro"],
  mobula: ["mobula"],
  goplus: ["goplus"],
  defillama: ["defillama"],
  btc_onchain: ["btc_onchain"],
};

const MACRO_QUOTA_IDS = [
  "cftc_cot",
  "us_treasury",
  "etf_flows",
  "finnhub",
  "tradingeconomics",
  "cryptopanic",
  "marketaux",
  "fmp",
  "twelvedata",
  "massive",
];

function normalizeSubTab(raw?: string): DataHubSubTab {
  if (raw === "custom") return "storage";
  return raw === "solana" || raw === "macro" || raw === "storage"
    ? raw
    : "exchanges";
}

export function DataPluginsPanel({
  initialSubTab = "exchanges",
  controlledSubTab,
  hideSubTabs = false,
  onOpenWalletsUsage,
  onOpenExecutionWallets,
  onOpenAIProviders,
}: {
  initialSubTab?: string;
  controlledSubTab?: DataHubSubTab;
  hideSubTabs?: boolean;
  onOpenWalletsUsage?: () => void;
  onOpenExecutionWallets?: (venue: string) => void;
  onOpenAIProviders?: () => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const { pushNotification } = useWorkspace();

  const defaultTab = controlledSubTab ?? normalizeSubTab(initialSubTab);
  const [internalSubTab, setSubTab] = useState(defaultTab);
  const subTab = controlledSubTab ?? internalSubTab;
  const [plugins, setPlugins] = useState<DataPluginView[]>([]);
  const [storageInventory, setStorageInventory] =
    useState<StorageInventory | null>(null);
  const [selectedId, setSelectedId] = useState<string>("");
  const [busy, setBusy] = useState(false);
  const setError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "system",
        tone: "error",
        styleOverride: "toast",
        sound: "error",
        title: clean,
        dedupeKey: `data-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );
  const setNotice = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "system",
        tone: "success",
        styleOverride: "toast",
        title: clean,
        dedupeKey: `data-notice:${clean}`,
        durationMs: 3800,
      });
    },
    [pushNotification],
  );

  // Editable fields for the selected plugin
  const [editEndpoint, setEditEndpoint] = useState("");
  const [editApiKey, setEditApiKey] = useState("");
  const [addingCustom, setAddingCustom] = useState(false);
  const [customName, setCustomName] = useState("");
  const [customEndpoint, setCustomEndpoint] = useState("");
  const [uploadVenue, setUploadVenue] = useState<string | null>(null);

  const stepUp = useWalletStepUp({
    core,
    setBusy,
    setError,
    t,
  });

  useEffect(() => {
    setSubTab(defaultTab);
    setSelectedId(
      defaultTab === "exchanges" ? feedVenue(window.location.hash) : "",
    );
    setAddingCustom(false);
  }, [defaultTab]);

  const load = useCallback(async () => {
    if (core.mode !== "ready") return;
    setError("");
    try {
      const [res, inv] = await Promise.all([
        fetchDataPlugins(core),
        fetchStorageInventory(core).catch(() => null),
      ]);
      setPlugins(res.plugins ?? []);
      setStorageInventory(inv);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load plugins");
    }
  }, [core.mode, core.request]);

  useEffect(() => {
    void load();
  }, [load]);

  const groups = useMemo(() => {
    const isOnChain = (p: DataPluginView) =>
      p.id === "solana" ||
      p.kind === "solana_ohlcv" ||
      p.kind === "solana_security" ||
      p.kind === "multichain_dex" ||
      p.kind === "onchain_data";
    const isMacroInstitutional = (p: DataPluginView) =>
      p.category === "news" ||
      p.category === "predictions" ||
      p.kind === "macro_institutional" ||
      p.id === "fred" ||
      p.id === "sec_edgar";
    const venues = plugins.filter(
      (p) =>
        p.category === "exchanges" &&
        !isOnChain(p) &&
        !isMacroInstitutional(p) &&
        p.id !== "custom",
    );
    const priority = (p: DataPluginView) =>
      p.id === "hyperliquid" ? 0 : p.id === "lighter" ? 1 : 2;
    return {
      exchanges: venues.sort((a, b) => priority(a) - priority(b)),
      macro: plugins.filter(isMacroInstitutional),
      solana: plugins.filter(isOnChain),
      storage: [],
    };
  }, [plugins]);
  const tabPlugins = groups[subTab];

  const exchanges = subTab === "exchanges";
  const health = useMarketHealth(core, exchanges);
  const [recording, setRecording] = useState<RecorderStatus>();
  useEffect(() => {
    if (!exchanges || core.mode !== "ready") return;
    let active = true;
    setRecording(undefined);
    void fetchRecorderStatus(core)
      .then((value) => {
        if (active) setRecording(value);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [exchanges, core.mode, core.request]);
  function exchangeStatus(p: DataPluginView) {
    return (
      [p.dataFeedEnabled && t("Feed"), p.tradingEnabled && t("Trading")]
        .filter(Boolean)
        .join(" · ") || t("Off")
    );
  }
  const activePlugin =
    tabPlugins.find((p) => p.id === selectedId) ?? tabPlugins[0] ?? null;

  useEffect(() => {
    setEditEndpoint(activePlugin?.endpoint ?? "");
    setEditApiKey("");
  }, [activePlugin?.id, activePlugin?.endpoint]);

  const storageByVenue = useMemo(() => {
    const m = new Map<string, VenueStorageSummary>();
    for (const v of storageInventory?.byVenue ?? []) {
      m.set(v.venue, v);
    }
    return m;
  }, [storageInventory]);

  const configuredKeySet = useMemo(
    () => new Set(plugins.filter((p) => p.hasApiKey).map((p) => p.id)),
    [plugins],
  );

  async function onToggle(
    id: string,
    patch: Pick<
      DataPluginPatch,
      "enabled" | "dataFeedEnabled" | "tradingEnabled"
    >,
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const save = async (proof?: string) => {
        await updateDataPlugin(core, id, patch, proof);
        await load();
      };
      if (patch.tradingEnabled === undefined) await save();
      else
        await stepUp.runWithStepUp(
          "data-plugin",
          "*",
          save,
          undefined,
          undefined,
          [
            {
              label: t("Exchange"),
              value: plugins.find((p) => p.id === id)?.name ?? id,
            },
            {
              label: t("Trading"),
              value: patch.tradingEnabled ? t("Enable") : t("Disable"),
            },
          ],
        );
    } catch (e) {
      setError(e instanceof Error ? e.message : "Update failed");
    } finally {
      setBusy(false);
    }
  }

  async function onSaveDetail(e: React.FormEvent) {
    e.preventDefault();
    if (!activePlugin || (exchanges && activePlugin.builtIn)) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const patch: Record<string, unknown> = {
        endpoint: editEndpoint.trim(),
      };
      if (editApiKey.trim()) patch.apiKey = editApiKey.trim();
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
        setNotice(t("Saved"));
        await load();
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Save failed");
    } finally {
      setBusy(false);
    }
  }

  async function probePlugin(id: string) {
    const updated = await testDataPlugin(core, id);
    setPlugins((cur) => cur.map((x) => (x.id === id ? updated : x)));
    if (updated.lastError || updated.lastStatus === "error")
      throw new Error(updated.lastError || t("Error"));
    return updated;
  }

  async function onTest(id: string) {
    setBusy(true);
    try {
      const updated = await probePlugin(id);
      const ready = `${t("Ready")} (${updated.lastLatencyMs ?? 0}ms)`;
      setNotice(
        updated.lastStatus === "disabled"
          ? `${ready} · ${t("Disabled")}`
          : ready,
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
      const targetCategory: PluginCategory =
        subTab === "macro" ? "news" : "exchanges";
      const created = await addCustomDataPlugin(core, {
        name: customName.trim(),
        category: targetCategory,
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

  async function onRestoreDefaultFeeds() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await startCoreMarketFeeds(core, {
        scope: "trading",
        forceReset: true,
      });
      notifyDataPluginsChanged();
      await load();
      setNotice(
        `${t("Default feeds restored")} (${res.enabled.length} ${t("active")})`,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not restore defaults"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onRepairVenueGaps(venue: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await repairStorageGaps(core, { venue });
      setNotice(
        res.gapsFilled > 0
          ? `${t("Repaired")} ${res.gapsFilled} ${t("gaps")} (+${res.barsInserted.toLocaleString()} ${t("bars")})`
          : res.errors && res.errors.length > 0
            ? res.errors[0]
            : t("No missing bars to fill"),
      );
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Gap repair failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onExportVenueZip(venue: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await downloadStorageExport(core, { venue, format: "zip" });
      setNotice(`${t("Downloaded")} ${res.filename}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Export failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      className="data-plugins-panel"
      data-testid={hideSubTabs ? undefined : "data-apis-hub"}
    >
      {(!hideSubTabs || subTab !== "storage") && (
        <div className="settings-modal-row">
          {!hideSubTabs ? (
            <div className="appearance-segmented" role="tablist">
              {SUB_TABS.map((item) => {
                const count =
                  item.id === "storage"
                    ? (storageInventory?.totalSeries ?? 0)
                    : groups[item.id].filter((p) => p.enabled).length;
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="tab"
                    data-testid={`data-hub-tab-${item.id}`}
                    aria-selected={subTab === item.id}
                    className={subTab === item.id ? "active" : undefined}
                    onClick={() => {
                      setSubTab(item.id);
                      setSelectedId("");
                      setAddingCustom(false);
                    }}
                  >
                    {t(item.label)} {count > 0 ? `(${count})` : ""}
                  </button>
                );
              })}
            </div>
          ) : (
            <strong>
              {t(
                SUB_TABS.find((item) => item.id === subTab)?.label ??
                  "Data & APIs",
              )}
            </strong>
          )}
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
            {subTab === "exchanges" && (
              <button
                type="button"
                className="secondary"
                data-testid="data-hub-restore-defaults-btn"
                disabled={busy}
                onClick={() => void onRestoreDefaultFeeds()}
              >
                <RotateCcw size={13} aria-hidden="true" />
                <span>{t("Restore Defaults")}</span>
              </button>
            )}
            {(subTab === "exchanges" ||
              subTab === "macro" ||
              subTab === "solana") && (
              <button
                type="button"
                className="secondary"
                onClick={() => setAddingCustom((v) => !v)}
              >
                <Plus size={14} aria-hidden="true" />
                <span>{t("Add source")}</span>
              </button>
            )}
            {subTab === "solana" && onOpenWalletsUsage && (
              <button
                type="button"
                className="secondary"
                data-testid="data-hub-wallets-usage-btn"
                onClick={onOpenWalletsUsage}
              >
                <ExternalLink size={13} aria-hidden="true" />
                <span>{t("Wallet RPCs")}</span>
              </button>
            )}
          </div>
        </div>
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
                placeholder="Custom RSS / Feed API"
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

      {subTab === "storage" ? (
        <DataStoragePanel />
      ) : subTab === "macro" ? (
        <>
          <NewsDataHubExtras
            core={core}
            t={t}
            onPacksChanged={() => void load()}
            onManageAIProviders={onOpenAIProviders}
            newsApiPlugins={plugins.filter((p) =>
              [
                "finnhub",
                "marketaux",
                "fmp",
                "twelvedata",
                "massive",
                "cryptopanic",
                "tradingeconomics",
                "fred",
                "sec_edgar",
                "cftc_cot",
                "us_treasury",
                "etf_flows",
              ].includes(p.id),
            )}
            onTestPlugin={probePlugin}
            onSavePluginKey={async (pluginId, patch) => {
              if (patch.apiKey !== undefined || patch.apiSecret !== undefined) {
                await stepUp.runWithStepUp(
                  "data-plugin",
                  "*",
                  async (stepUpToken) => {
                    await updateDataPlugin(core, pluginId, patch, stepUpToken);
                  },
                );
              } else {
                await updateDataPlugin(core, pluginId, patch);
              }
              await load();
            }}
            macroQuotasSlot={
              <div
                className="settings-modal-card"
                data-testid="data-macro-quotas-card"
              >
                <div className="settings-modal-row">
                  <span className="nws-api-name-row">
                    <Shield size={14} aria-hidden="true" />
                    <strong>{t("News & Macro Usage")}</strong>
                  </span>
                </div>
                <ServiceQuotasSection
                  core={core}
                  category="data_api"
                  serviceIds={MACRO_QUOTA_IDS}
                  configuredPluginIds={configuredKeySet}
                  compact
                  t={t}
                />
              </div>
            }
          />
        </>
      ) : (
        <>
          <div className="settings-providers-grid">
            <div className="settings-providers-list">
              {tabPlugins.map((p) => {
                const tel = p.telemetry;
                const dotState = !p.enabled
                  ? "disabled"
                  : tel?.geoBlocked || p.lastStatus === "error"
                    ? "error"
                    : (tel?.rateLimitsToday ?? 0) > 0 ||
                        (tel?.errorsToday ?? 0) > 0
                      ? "warn"
                      : p.lastStatus === "ready" || tel?.requestsToday
                        ? "ready"
                        : undefined;
                const vStore = storageByVenue.get(p.id);
                return (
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
                        data-state={dotState}
                        aria-hidden="true"
                      />
                      <span className="settings-provider-meta">
                        <strong>{p.name}</strong>
                        <small>
                          {exchanges
                            ? exchangeStatus(p)
                            : p.enabled
                              ? t("Active")
                              : t("Disabled")}
                          {!exchanges &&
                          getApiProviderGuide(p.id)?.tier === "Free"
                            ? ` · ${t("Free · Public")}`
                            : ""}
                          {tel?.geoBlocked
                            ? ` · ${t("Geo-blocked")}`
                            : (tel?.rateLimitsToday ?? 0) > 0
                              ? " · 429"
                              : (tel?.requestsToday ?? 0) > 0
                                ? ` · ${tel?.requestsToday} req`
                                : vStore && vStore.totalBars > 0
                                  ? ` · ${vStore.totalBars.toLocaleString()} ${t("bars")}`
                                  : ""}
                          {p.hasApiKey && !(exchanges && p.builtIn)
                            ? ` · ${t("Key")}`
                            : ""}
                        </small>
                      </span>
                    </button>
                    {!exchanges && (
                      <ToggleSwitch
                        checked={p.enabled}
                        disabled={busy}
                        hideLabel
                        label={`${t("Enable")} ${p.name}`}
                        onChange={(checked) =>
                          void onToggle(p.id, {
                            enabled: checked,
                            dataFeedEnabled: checked && p.supportsFeed,
                          })
                        }
                      />
                    )}
                  </div>
                );
              })}
            </div>

            <div className="settings-providers-detail">
              {activePlugin ? (
                <form
                  onSubmit={(e) => void onSaveDetail(e)}
                  className="data-plugin-detail-form"
                >
                  <div className="settings-modal-row">
                    <span className="nws-api-name-row">
                      <strong>{activePlugin.name}</strong>
                      {(() => {
                        const guide = getApiProviderGuide(activePlugin.id);
                        if (!guide || (exchanges && activePlugin.builtIn))
                          return null;
                        return (
                          <>
                            <span
                              className="wt-help-ico"
                              data-tooltip={t(guide.help)}
                              title={t(guide.help)}
                              aria-label={t(guide.help)}
                            >
                              <CircleHelp size={12} aria-hidden="true" />
                            </span>
                            <a
                              className="nws-api-key-link"
                              href={guide.docsUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                            >
                              <span>
                                {guide.tier === "Free"
                                  ? t("Docs")
                                  : t("Get API key")}
                              </span>
                              <ExternalLink size={10} aria-hidden="true" />
                            </a>
                          </>
                        );
                      })()}
                    </span>
                    <span
                      className="provider-model-pill"
                      data-state={activePlugin.enabled ? "ready" : "stale"}
                    >
                      {exchanges
                        ? exchangeStatus(activePlugin)
                        : activePlugin.enabled
                          ? t("Active")
                          : t("Disabled")}
                    </span>
                  </div>

                  {(() => {
                    const tel =
                      exchanges && health !== undefined
                        ? health?.[activePlugin.id]
                        : activePlugin.telemetry;
                    const vStore = storageByVenue.get(activePlugin.id);
                    const isStorageVenue = MARKET_STORAGE_VENUES.has(
                      activePlugin.id,
                    );
                    if (!exchanges && !tel && !vStore && !isStorageVenue)
                      return null;
                    const errText = tel?.geoBlocked
                      ? t("Geo-blocked from this region (HTTP 451)")
                      : tel?.cooldownSec
                        ? ""
                        : tel
                          ? tel.lastError
                          : activePlugin.lastError;
                    const metrics = healthMetrics(tel);
                    return (
                      <div
                        className="data-telemetry-card"
                        data-testid="plugin-telemetry-card"
                      >
                        <div className="data-telemetry-head">
                          <span className="nws-api-name-row">
                            <Activity size={13} aria-hidden="true" />
                            <strong>{t("Data Health")}</strong>
                          </span>
                          <span className="mono subtle">
                            {formatWsStateLabel(
                              tel?.wsState ||
                                (tel?.lastSuccessAt ? "idle" : undefined),
                              exchanges
                                ? activePlugin.dataFeedEnabled
                                : activePlugin.enabled,
                              t,
                            )}
                          </span>
                        </div>
                        <div className="data-telemetry-grid">
                          {Object.entries(metrics).map(([label, value]) => (
                            <div className="data-telemetry-cell" key={label}>
                              <span className="subtle">{t(label)}</span>
                              <strong className="mono">
                                {value.toLocaleString()}
                              </strong>
                            </div>
                          ))}
                        </div>
                        {exchanges && recording && (
                          <div className="mono subtle">
                            {t("Recording")} ·{" "}
                            {recording.running
                              ? t("On")
                              : recording.enabled
                                ? t("Paused")
                                : t("Off")}{" "}
                            · {(recording.diskUsageBytes / 1048576).toFixed(1)}{" "}
                            / {recording.config.maxDiskMb} MiB
                          </div>
                        )}
                        {tel?.wsStreams &&
                          Object.entries(tel.wsStreams)
                            .filter(
                              ([, s]) => s.state === "gap" || s.missingFrom,
                            )
                            .map(([key, s]) => (
                              <div key={key} className="data-telemetry-alert">
                                {key} · {t("Data gap")}
                                {s.missingFrom
                                  ? " · " +
                                    new Date(
                                      s.missingFrom * 1000,
                                    ).toLocaleString()
                                  : ""}
                              </div>
                            ))}
                        {isStorageVenue && (
                          <span className="mono subtle">
                            {t("Stored Bars")} ·{" "}
                            {storageInventory
                              ? (vStore?.totalBars ?? 0).toLocaleString()
                              : "—"}
                            {vStore?.firstTime && vStore.lastTime
                              ? " · " +
                                new Date(
                                  vStore.firstTime * 1000,
                                ).toLocaleDateString() +
                                " – " +
                                new Date(
                                  vStore.lastTime * 1000,
                                ).toLocaleDateString()
                              : ""}
                          </span>
                        )}
                        {errText && (
                          <div className="data-telemetry-alert" role="status">
                            <AlertTriangle size={12} aria-hidden="true" />
                            <span>{errText}</span>
                          </div>
                        )}
                        {isStorageVenue && (
                          <div className="agent-actions data-telemetry-actions">
                            <button
                              type="button"
                              className="secondary"
                              disabled={busy}
                              data-testid="plugin-repair-gaps-btn"
                              onClick={() =>
                                void onRepairVenueGaps(activePlugin.id)
                              }
                            >
                              <Wrench size={12} aria-hidden="true" />
                              <span>{t("Repair Gaps")}</span>
                            </button>
                            <button
                              type="button"
                              className="secondary"
                              disabled={
                                busy || !vStore || vStore.totalBars === 0
                              }
                              data-testid="plugin-export-zip-btn"
                              onClick={() =>
                                void onExportVenueZip(activePlugin.id)
                              }
                            >
                              <Download size={12} aria-hidden="true" />
                              <span>{t("Download ZIP")}</span>
                            </button>
                            <button
                              type="button"
                              className="secondary"
                              disabled={busy}
                              data-testid="plugin-upload-history-btn"
                              onClick={() => setUploadVenue(activePlugin.id)}
                            >
                              <Upload size={12} aria-hidden="true" />
                              <span>{t("Upload History")}</span>
                            </button>
                          </div>
                        )}
                      </div>
                    );
                  })()}

                  {activePlugin.builtIn &&
                    activePlugin.supportsTrading &&
                    (activePlugin.id === "hyperliquid" ||
                      activePlugin.id === "lighter") && (
                      <div className="settings-modal-row">
                        <span>{t("Trading")}</span>
                        <ToggleSwitch
                          checked={
                            activePlugin.enabled && activePlugin.tradingEnabled
                          }
                          disabled={busy}
                          hideLabel
                          label={`${t("Trading")} ${activePlugin.name}`}
                          onChange={(tradingEnabled) =>
                            void onToggle(activePlugin.id, { tradingEnabled })
                          }
                        />
                      </div>
                    )}

                  {activePlugin.supportsFeed && (
                    <div className="settings-modal-row">
                      <span>{t("Data Feed")}</span>
                      <ToggleSwitch
                        checked={activePlugin.dataFeedEnabled}
                        disabled={busy}
                        hideLabel
                        label={`${t("Data Feed")} ${activePlugin.name}`}
                        onChange={(v) =>
                          void onToggle(activePlugin.id, { dataFeedEnabled: v })
                        }
                      />
                    </div>
                  )}

                  {(activePlugin.id === "hyperliquid" ||
                    activePlugin.id === "lighter" ||
                    activePlugin.id === "solana") && (
                    <div className="settings-modal-row">
                      <span>{t("Execution Wallets")}</span>
                      {onOpenExecutionWallets || onOpenWalletsUsage ? (
                        <button
                          type="button"
                          className="wt-btn-soft"
                          data-testid="plugin-manage-wallets-btn"
                          onClick={() =>
                            onOpenExecutionWallets
                              ? onOpenExecutionWallets(activePlugin.id)
                              : onOpenWalletsUsage?.()
                          }
                        >
                          <span>{t("Manage in Wallets")}</span>
                          <ExternalLink size={11} aria-hidden="true" />
                        </button>
                      ) : (
                        <span className="subtle">
                          {t("Managed in Wallets")}
                        </span>
                      )}
                    </div>
                  )}

                  {subTab === "solana" &&
                    ONCHAIN_PLUGIN_QUOTA_IDS[activePlugin.id] && (
                      <div
                        className="data-inline-quota-card"
                        data-testid="data-solana-quotas-card"
                      >
                        <div className="provider-quota-inline-head">
                          <Shield size={13} aria-hidden="true" />
                          <strong>{t("Usage & Limits")}</strong>
                        </div>
                        <ServiceQuotasSection
                          core={core}
                          category="data_api"
                          serviceIds={ONCHAIN_PLUGIN_QUOTA_IDS[activePlugin.id]}
                          compact
                          t={t}
                        />
                      </div>
                    )}

                  {!(exchanges && activePlugin.builtIn) && (
                    <>
                      {" "}
                      <label>
                        {t("Endpoint")}
                        <input
                          value={editEndpoint}
                          onChange={(e) => setEditEndpoint(e.target.value)}
                          placeholder="https://..."
                        />
                      </label>
                      {getApiProviderGuide(activePlugin.id)?.tier === "Free" ? (
                        <div className="settings-modal-row">
                          <span>{t("Authentication")}</span>
                          <span
                            className="provider-model-pill"
                            data-state="ready"
                          >
                            {t("Free · Public")}
                          </span>
                        </div>
                      ) : (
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
                      )}
                    </>
                  )}
                  <div className="agent-actions">
                    {!(exchanges && activePlugin.builtIn) && (
                      <button type="submit" className="primary" disabled={busy}>
                        {t("Save")}
                      </button>
                    )}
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
        </>
      )}

      {uploadVenue && (
        <HistoricalUploadModal
          initialVenue={uploadVenue}
          initialSymbol="BTC"
          initialInterval="1h"
          onClose={() => setUploadVenue(null)}
          onUploaded={() => {
            setUploadVenue(null);
            notifyDataPluginsChanged();
            void load();
          }}
        />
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
