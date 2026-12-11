import { useCallback, useEffect, useMemo, useState } from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { ExternalLink, Plus, RefreshCw, Trash2, Upload } from "../icons";
import {
  addCustomDataPlugin,
  deleteCustomDataPlugin,
  fetchDataPlugins,
  notifyDataPluginsChanged,
  testDataPlugin,
  updateDataPlugin,
  type DataPluginView,
  type DataPluginsSummary,
  type PluginCategory,
} from "../data-plugins";
import {
  deleteCustomMarketFeed,
  fetchCustomFeeds,
  type CustomFeedSummary,
} from "../market-data";
import { ServiceQuotasSection } from "./ServiceQuotasSection";
import { HistoricalUploadModal } from "./trade/HistoricalUploadModal";
import { ToggleSwitch } from "./shared";
import { StepUpModal } from "./wallets/StepUpModal";
import { useWalletStepUp } from "./wallets/useWalletStepUp";
import { NewsDataHubExtras } from "./news/NewsDataHubExtras";

export type DataHubSubTab =
  "exchanges" | "macro" | "solana" | "custom" | "quotas";

const SUB_TABS: { id: DataHubSubTab; label: string }[] = [
  { id: "exchanges", label: "Exchanges & Feeds" },
  { id: "macro", label: "Macro & News" },
  { id: "solana", label: "Solana & On-Chain" },
  { id: "custom", label: "Custom CSV" },
  { id: "quotas", label: "Quotas" },
];

function normalizeSubTab(raw?: string): DataHubSubTab {
  switch (raw) {
    case "exchanges":
    case "macro":
    case "solana":
    case "custom":
    case "quotas":
      return raw;
    default:
      return "exchanges";
  }
}

export function DataPluginsPanel({
  initialSubTab = "exchanges",
  controlledSubTab,
  hideSubTabs = false,
  onOpenWalletsUsage,
}: {
  initialSubTab?: string;
  controlledSubTab?: DataHubSubTab;
  hideSubTabs?: boolean;
  onOpenWalletsUsage?: () => void;
}) {
  const { t } = useUI();
  const core = useCore();

  const [internalSubTab, setInternalSubTab] = useState<DataHubSubTab>(() =>
    normalizeSubTab(controlledSubTab ?? initialSubTab),
  );
  const subTab: DataHubSubTab = controlledSubTab ?? internalSubTab;
  const setSubTab = setInternalSubTab;
  const [plugins, setPlugins] = useState<DataPluginView[]>([]);
  const [customFeeds, setCustomFeeds] = useState<CustomFeedSummary[]>([]);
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
  const [addingCustom, setAddingCustom] = useState(false);
  const [customName, setCustomName] = useState("");
  const [customEndpoint, setCustomEndpoint] = useState("");
  const [uploadOpen, setUploadOpen] = useState(false);

  const stepUp = useWalletStepUp({
    core,
    setBusy,
    setError,
    t,
  });

  useEffect(() => {
    if (controlledSubTab) {
      setInternalSubTab(controlledSubTab);
    } else {
      setInternalSubTab(normalizeSubTab(initialSubTab));
    }
    setSelectedId("");
    setAddingCustom(false);
  }, [controlledSubTab, initialSubTab]);

  const load = useCallback(async () => {
    if (core.mode !== "ready") return;
    setError("");
    try {
      const [res, feeds] = await Promise.all([
        fetchDataPlugins(core),
        fetchCustomFeeds(core).catch(() => [] as CustomFeedSummary[]),
      ]);
      setPlugins(res.plugins ?? []);
      setCustomFeeds(feeds ?? []);
      if (res.summary) setSummary(res.summary);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load plugins");
    }
  }, [core.mode, core.request]);

  useEffect(() => {
    void load();
  }, [load]);

  const tabPlugins = useMemo(() => {
    if (subTab === "exchanges") {
      return plugins.filter(
        (p) =>
          p.category === "exchanges" &&
          p.kind !== "solana_ohlcv" &&
          p.kind !== "solana_security" &&
          p.id !== "fred" &&
          p.id !== "sec_edgar" &&
          p.id !== "custom",
      );
    }
    if (subTab === "macro") {
      return plugins.filter(
        (p) =>
          p.category === "news" ||
          p.category === "predictions" ||
          p.id === "fred" ||
          p.id === "sec_edgar",
      );
    }
    if (subTab === "solana") {
      return plugins.filter(
        (p) =>
          p.id === "solana" ||
          p.kind === "solana_ohlcv" ||
          p.kind === "solana_security",
      );
    }
    return [];
  }, [plugins, subTab]);

  const activePlugin =
    tabPlugins.find((p) => p.id === selectedId) ?? tabPlugins[0] ?? null;

  useEffect(() => {
    setEditEndpoint(activePlugin?.endpoint ?? "");
    setEditApiKey("");
  }, [activePlugin?.id, activePlugin?.endpoint]);

  const tabCounts = useMemo(() => {
    const isSol = (p: DataPluginView) =>
      p.id === "solana" ||
      p.kind === "solana_ohlcv" ||
      p.kind === "solana_security";
    const isMacro = (p: DataPluginView) =>
      p.category === "news" ||
      p.category === "predictions" ||
      p.id === "fred" ||
      p.id === "sec_edgar";
    const isExchange = (p: DataPluginView) =>
      p.category === "exchanges" &&
      p.kind !== "solana_ohlcv" &&
      p.kind !== "solana_security" &&
      p.id !== "fred" &&
      p.id !== "sec_edgar" &&
      p.id !== "custom";
    return {
      exchanges: plugins.filter((p) => p.enabled && isExchange(p)).length,
      macro: plugins.filter((p) => p.enabled && isMacro(p)).length,
      solana: plugins.filter((p) => p.enabled && isSol(p)).length,
      custom: customFeeds.length,
      quotas: 0,
    };
  }, [plugins, customFeeds.length, summary]);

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
      notifyDataPluginsChanged();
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
        notifyDataPluginsChanged();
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
      notifyDataPluginsChanged();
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
      notifyDataPluginsChanged();
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Delete failed");
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteCustomFeed(feed: CustomFeedSummary) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await deleteCustomMarketFeed(
        core,
        feed.venue || "custom",
        feed.symbol,
        feed.interval,
      );
      setNotice(`${t("Removed")} ${feed.symbol} (${feed.interval})`);
      notifyDataPluginsChanged();
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Remove failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      className="data-plugins-panel"
      data-testid={hideSubTabs ? undefined : "data-apis-hub"}
    >
      <div className="settings-modal-row">
        {!hideSubTabs ? (
          <div className="appearance-segmented" role="tablist">
            {SUB_TABS.map((item) => {
              const count = tabCounts[item.id];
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
          {subTab === "custom" && (
            <button
              type="button"
              className="primary"
              data-testid="data-hub-upload-csv-btn"
              onClick={() => setUploadOpen(true)}
            >
              <Upload size={14} aria-hidden="true" />
              <span>{t("Upload CSV / JSON")}</span>
            </button>
          )}
          {(subTab === "solana" || subTab === "quotas") &&
            onOpenWalletsUsage && (
              <button
                type="button"
                className="secondary"
                data-testid="data-hub-wallets-usage-btn"
                onClick={onOpenWalletsUsage}
              >
                <ExternalLink size={13} aria-hidden="true" />
                <span>{t("Wallet RPCs & Quotas")}</span>
              </button>
            )}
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

      {subTab === "custom" ? (
        <div
          className="settings-modal-card data-hub-custom-list"
          data-testid="data-hub-custom-feeds"
        >
          {customFeeds.length === 0 ? (
            <div className="settings-modal-row">
              <span className="subtle">
                {t(
                  "No custom CSV or JSON series imported yet. Upload historical bars for local backtesting and paper execution.",
                )}
              </span>
            </div>
          ) : (
            customFeeds.map((feed) => (
              <div
                key={`${feed.venue || "custom"}:${feed.symbol}:${feed.interval}`}
                className="settings-modal-row data-hub-custom-row"
              >
                <span>
                  <strong className="mono">{feed.symbol}</strong>{" "}
                  <small className="subtle mono">
                    {feed.venue || "custom"} · {feed.interval} ·{" "}
                    {feed.barCount ?? 0} {t("bars")}
                  </small>
                </span>
                <button
                  type="button"
                  className="secondary"
                  disabled={busy}
                  data-testid={`data-hub-delete-feed-${feed.symbol}`}
                  onClick={() => void onDeleteCustomFeed(feed)}
                >
                  <Trash2 size={13} aria-hidden="true" />
                  <span>{t("Remove")}</span>
                </button>
              </div>
            ))
          )}
        </div>
      ) : subTab === "quotas" ? (
        <div data-testid="data-hub-quotas-view">
          <ServiceQuotasSection core={core} category="data_api" compact t={t} />
        </div>
      ) : subTab === "macro" ? (
        <NewsDataHubExtras
          core={core}
          t={t}
          onPacksChanged={() => void load()}
          apiPluginsPanel={
            <div className="settings-providers-grid nws-macro-plugin-grid">
              <div className="settings-providers-list">
                {tabPlugins
                  .filter(
                    (p) =>
                      p.hasApiKey ||
                      p.custom ||
                      p.id === "finnhub-news" ||
                      p.id === "cryptopanic" ||
                      p.id === "alpaca-news-ws" ||
                      p.id === "treeofalpha-ws" ||
                      p.id === "polymarket-top" ||
                      p.id === "worldmonitor-local",
                  )
                  .map((p) => (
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
                      <span className="subtle">
                        {activePlugin.enabled ? t("Active") : t("Disabled")}
                      </span>
                    </div>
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
          }
        />
      ) : (
        <div className="settings-providers-grid">
          <div className="settings-providers-list">
            {tabPlugins.map((p) => (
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
                      {subTab === "exchanges"
                        ? p.id === "hyperliquid" || p.id === "solana"
                          ? ` · ${t("Live + Paper")}`
                          : ` · ${t("Feed + Paper")}`
                        : ""}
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
                        }).then(() => {
                          notifyDataPluginsChanged();
                          return load();
                        })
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
                              notifyDataPluginsChanged();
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
      )}

      {uploadOpen && (
        <HistoricalUploadModal
          initialVenue="custom"
          initialSymbol="BTC"
          initialInterval="1h"
          onClose={() => setUploadOpen(false)}
          onUploaded={() => {
            setUploadOpen(false);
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
