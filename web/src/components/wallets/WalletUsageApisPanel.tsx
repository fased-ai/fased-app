import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  Activity,
  CircleHelp,
  Database,
  ExternalLink,
  KeyRound,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Settings2,
  Shield,
  Trash2,
} from "../../icons";
import { getApiProviderGuide } from "../shared/api-provider-guides";
import {
  DATA_PLUGINS_CHANGED_EVENT,
  fetchDataPlugins,
  testDataPlugin,
  updateDataPlugin,
  type DataPluginView,
} from "../../data-plugins";
import { Dialog } from "../shared";
import {
  fetchHeliusAdminUsage,
  listServiceQuotas,
  saveHeliusAdminCredentials,
  upsertServiceQuota,
  type CoreRequestOnly,
  type HeliusUsageReport,
  type ServiceQuotaRule,
} from "../../wallets";
import { ServiceQuotasSection } from "../ServiceQuotasSection";

const ENGINE_DEFS = [
  { key: "mine", label: "Mining" },
  { key: "wallets", label: "Wallets & Stats" },
  { key: "trade", label: "Trading" },
  { key: "watch", label: "Watchlist" },
  { key: "osint", label: "Investigate" },
] as const;

const BYOK_SOLANA_PROVIDER_IDS = [
  "birdeye",
  "coingecko_pro",
  "mobula",
] as const;

export function WalletUsageApisPanel({
  core,
  runWithStepUp,
  t,
}: {
  core: CoreRequestOnly;
  runWithStepUp?: (
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
  ) => Promise<boolean | void>;
  t: (key: string) => string;
}) {
  const [heliusUsage, setHeliusUsage] = useState<HeliusUsageReport | null>(
    null,
  );
  const [heliusLabel, setHeliusLabel] = useState("");
  const [heliusProjectId, setHeliusProjectId] = useState("");
  const [heliusApiKey, setHeliusApiKey] = useState("");
  const [heliusLowPct, setHeliusLowPct] = useState("20");
  const [heliusLoading, setHeliusLoading] = useState(false);

  const [heliusQuota, setHeliusQuota] = useState<ServiceQuotaRule | null>(null);
  const [engineCaps, setEngineCaps] = useState<Record<string, string>>({});

  const [busy, setBusy] = useState(false);
  const [heliusModalOpen, setHeliusModalOpen] = useState(false);
  const [byokPlugins, setByokPlugins] = useState<DataPluginView[]>([]);
  const [byokEditTarget, setByokEditTarget] = useState<DataPluginView | null>(
    null,
  );
  const [byokKeyInput, setByokKeyInput] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const coreRequest = core.request;
  const loadAll = useCallback(async () => {
    setHeliusLoading(true);
    try {
      const reqCore: CoreRequestOnly = { request: coreRequest };
      const [hRes, qRes, pRes] = await Promise.allSettled([
        fetchHeliusAdminUsage(reqCore),
        listServiceQuotas(reqCore),
        fetchDataPlugins(reqCore),
      ]);
      if (hRes.status === "fulfilled") setHeliusUsage(hRes.value);
      if (qRes.status === "fulfilled") {
        const hel =
          (qRes.value.quotas ?? []).find((q) => q.serviceId === "helius") ??
          null;
        setHeliusQuota(hel);
        const caps: Record<string, string> = {};
        for (const def of ENGINE_DEFS) {
          const val = hel?.engineLimits?.[def.key];
          caps[def.key] = val && val > 0 ? String(val) : "";
        }
        setEngineCaps(caps);
      }
      if (pRes.status === "fulfilled") {
        const list = pRes.value.plugins ?? [];
        setByokPlugins(
          BYOK_SOLANA_PROVIDER_IDS.map((id) =>
            list.find((p) => p.id === id),
          ).filter((p): p is DataPluginView => Boolean(p)),
        );
      }
    } finally {
      setHeliusLoading(false);
    }
  }, [coreRequest]);

  useEffect(() => {
    void loadAll();
    const onPluginsChanged = () => void loadAll();
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () =>
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
  }, [loadAll]);

  async function handleToggleByokProvider(p: DataPluginView) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const next = !p.enabled;
      await updateDataPlugin(core, p.id, {
        enabled: next,
        dataFeedEnabled: next,
      });
      await loadAll();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update provider"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleTestByokProvider(p: DataPluginView) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await testDataPlugin(core, p.id);
      setByokPlugins((cur) => cur.map((x) => (x.id === p.id ? res : x)));
      if (res.lastStatus === "ready") {
        setNotice(`${p.name}: ${t("Ready")} (${res.lastLatencyMs ?? 0}ms)`);
      } else {
        setError(res.lastError || `${p.name}: ${t("Probe failed")}`);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Probe failed"));
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveByokKey(e: FormEvent) {
    e.preventDefault();
    if (!byokEditTarget) return;
    const trimmed = byokKeyInput.trim();
    if (!trimmed) return;
    setBusy(true);
    setError("");
    setNotice("");
    const targetId = byokEditTarget.id;
    const targetName = byokEditTarget.name;
    const run = async (stepUpToken?: string) => {
      await updateDataPlugin(
        core,
        targetId,
        { apiKey: trimmed, enabled: true, dataFeedEnabled: true },
        stepUpToken,
      );
      setByokKeyInput("");
      setByokEditTarget(null);
      setNotice(`${targetName}: ${t("API key saved")}`);
      await loadAll();
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp("data-plugin", "*", run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not save provider key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleClearByokKey() {
    if (!byokEditTarget) return;
    setBusy(true);
    setError("");
    setNotice("");
    const targetId = byokEditTarget.id;
    const targetName = byokEditTarget.name;
    const run = async (stepUpToken?: string) => {
      await updateDataPlugin(
        core,
        targetId,
        { apiKey: "", enabled: false, dataFeedEnabled: false },
        stepUpToken,
      );
      setByokKeyInput("");
      setByokEditTarget(null);
      setNotice(`${targetName}: ${t("API key cleared")}`);
      await loadAll();
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp("data-plugin", "*", run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not clear provider key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveHeliusProject(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    const pid = heliusProjectId.trim();
    const key = heliusApiKey.trim();
    const lbl = heliusLabel.trim();
    const threshold = Math.max(1, Math.min(90, Number(heliusLowPct) || 20));
    const run = async (stepUpToken?: string) => {
      const next = await saveHeliusAdminCredentials(
        core,
        pid,
        key,
        stepUpToken,
        { action: "upsert", label: lbl, lowCreditPct: threshold },
      );
      setHeliusUsage(next);
      setHeliusLabel("");
      setHeliusProjectId("");
      setHeliusApiKey("");
      setNotice(t("Helius RPC project saved"));
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp("rpc", "helius-usage", run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Could not save Helius credentials"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRemoveHeliusProject(projectEntryId: string) {
    setBusy(true);
    setError("");
    setNotice("");
    const run = async (stepUpToken?: string) => {
      const next = await saveHeliusAdminCredentials(core, "", "", stepUpToken, {
        action: "delete",
        id: projectEntryId,
      });
      setHeliusUsage(next);
      setNotice(t("Helius RPC project removed"));
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp("rpc", "helius-usage", run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Could not remove Helius project"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveEnginePolicies(
    nextLimits: Record<string, number>,
    nextPaused: string[],
  ) {
    if (!heliusQuota) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await upsertServiceQuota(core, {
        ...heliusQuota,
        engineLimits: nextLimits,
        pausedEngines: nextPaused,
      });
      setHeliusQuota(res.quota);
      setNotice(t("Engine RPC quota updated"));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update engine quota"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleEnginePause(engineKey: string) {
    if (!heliusQuota) return;
    const pausedSet = new Set(heliusQuota.pausedEngines ?? []);
    if (pausedSet.has(engineKey)) {
      pausedSet.delete(engineKey);
    } else {
      pausedSet.add(engineKey);
    }
    const nextLimits: Record<string, number> = {};
    for (const def of ENGINE_DEFS) {
      const raw = Number(engineCaps[def.key] || "0");
      if (Number.isFinite(raw) && raw > 0) {
        nextLimits[def.key] = Math.floor(raw);
      }
    }
    await handleSaveEnginePolicies(nextLimits, Array.from(pausedSet));
  }

  async function handleSaveAllEngineCaps() {
    if (!heliusQuota) return;
    const nextLimits: Record<string, number> = {};
    for (const def of ENGINE_DEFS) {
      const raw = Number(engineCaps[def.key] || "0");
      if (Number.isFinite(raw) && raw > 0) {
        nextLimits[def.key] = Math.floor(raw);
      }
    }
    await handleSaveEnginePolicies(nextLimits, heliusQuota.pausedEngines ?? []);
  }

  const heliusProjects = heliusUsage?.projects ?? [];
  const heliusRemainingPct =
    heliusUsage?.pctRemaining !== undefined
      ? heliusUsage.pctRemaining
      : heliusUsage?.creditsLimit && heliusUsage.creditsLimit > 0
        ? Math.round(
            ((heliusUsage.creditsRemaining ?? 0) / heliusUsage.creditsLimit) *
              1000,
          ) / 10
        : 0;
  const heliusLowWarn = Boolean(
    heliusUsage?.configured &&
    (heliusUsage.lowAlert ||
      (heliusUsage.creditsLimit && heliusRemainingPct <= 20)),
  );

  return (
    <section className="wt-wmain wt-usage-grid" aria-label={t("Usage & APIs")}>
      {error && (
        <div className="wt-notice-err" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="wt-notice-ok" role="status">
          {notice}
        </div>
      )}

      <div className="wt-usage-cards">
        <div className="wt-wcard wt-helius-card">
          <div className="wt-helius-sync-bar">
            <div className="wt-helius-sync-left">
              <Activity size={14} aria-hidden="true" />
              <h3>{t("Helius RPC")}</h3>
              {!heliusUsage?.configured && (
                <span className="f-pill">{t("Not connected")}</span>
              )}
              {heliusLowWarn && (
                <span className="wt-notice-warn">
                  {`${t("Low Helius credits")} (${heliusRemainingPct}% ${t("left")})`}
                </span>
              )}
            </div>
            <div className="wt-helius-sync-actions">
              <button
                type="button"
                className="wt-btn-soft"
                disabled={heliusLoading || busy}
                onClick={() => void loadAll()}
              >
                <RefreshCw
                  size={13}
                  className={heliusLoading ? "is-spin" : undefined}
                  aria-hidden="true"
                />
                <span>{t("Refresh")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setHeliusModalOpen(true)}
              >
                <Plus size={13} aria-hidden="true" />
                <span>{t("Add Project")}</span>
              </button>
              {heliusUsage?.configured && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => setHeliusModalOpen(true)}
                >
                  <Settings2 size={13} aria-hidden="true" />
                  <span>{t("Manage")}</span>
                </button>
              )}
            </div>
          </div>

          {heliusUsage?.configured && heliusProjects.length > 0 && (
            <div className="wt-helius-project-list">
              {heliusProjects.map((p) => {
                const remPct =
                  p.pctRemaining ??
                  (p.creditsLimit && p.creditsLimit > 0
                    ? Math.round((p.creditsRemaining / p.creditsLimit) * 1000) /
                      10
                    : 0);
                return (
                  <div key={p.id} className="wt-helius-project-line">
                    <div className="wt-helius-project-title">
                      <strong>{p.label}</strong>
                      <span className="f-pill f-mono">
                        {p.projectIdMasked || p.id}
                      </span>
                      {p.plan && <span className="f-pill">{p.plan}</span>}
                      {p.lowAlert && (
                        <span className="wt-notice-warn">
                          {`${t("Low credits")} <= ${p.lowCreditPct ?? 20}%`}
                        </span>
                      )}
                    </div>
                    <div className="wt-helius-project-stats">
                      <span className="f-mono wt-helius-credits-left">
                        {p.error
                          ? p.error
                          : `${p.creditsRemaining.toLocaleString()} ${t("credits left")}${p.creditsLimit ? ` · ${remPct}% (${p.creditsUsed.toLocaleString()} / ${p.creditsLimit.toLocaleString()})` : ""}`}
                      </span>
                      {!p.error && (p.creditsLimit ?? 0) > 0 && (
                        <div className="wt-wusage-bar wt-helius-bar-inline">
                          <div
                            className={`wt-wusage-fill${p.lowAlert ? " is-low" : ""}`}
                            style={{
                              width: `${Math.max(2, Math.min(100, remPct))}%`,
                            }}
                          />
                        </div>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>

      {heliusModalOpen && (
        <Dialog
          onClose={() => setHeliusModalOpen(false)}
          title={t("Helius RPC Projects")}
        >
          <div className="wt-form-stack">
            <div className="wt-field-help-head">
              <span className="wt-field-hint">
                {t(
                  "Dashboard -> select project -> copy Project ID from Project Settings or URL (/projects/<id>), then copy your regular Helius API key from API Keys.",
                )}
              </span>
              <span
                className="wt-help-tip"
                data-tooltip={t(
                  "Helius requires the API key to belong to the exact Project ID entered. Add as many Helius projects as you want to monitor credits left and trigger low-credit alerts.",
                )}
              >
                <CircleHelp size={13} aria-hidden="true" />
              </span>
            </div>

            {heliusProjects.length > 0 && (
              <div className="wt-helius-modal-list">
                {heliusProjects.map((p) => (
                  <div key={p.id} className="wt-helius-modal-item">
                    <div>
                      <strong>{p.label}</strong>
                      <div className="f-mono wt-wmeta-note">
                        {`${p.projectIdMasked || p.id} · ${p.creditsRemaining.toLocaleString()} ${t("credits left")}`}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="f-icon-btn"
                      disabled={busy}
                      aria-label={`${t("Remove")} ${p.label}`}
                      data-tooltip={t("Remove")}
                      onClick={() => void handleRemoveHeliusProject(p.id)}
                    >
                      <Trash2 size={13} aria-hidden="true" />
                    </button>
                  </div>
                ))}
              </div>
            )}

            <form
              className="wt-form-stack"
              onSubmit={(e) => void handleSaveHeliusProject(e)}
            >
              <div className="wt-wform-row2">
                <div className="wt-field">
                  <label htmlFor="helius-proj-label">
                    {t("Label (optional)")}
                  </label>
                  <input
                    id="helius-proj-label"
                    type="text"
                    placeholder="Mainnet Node"
                    value={heliusLabel}
                    onChange={(e) => setHeliusLabel(e.target.value)}
                  />
                </div>
                <div className="wt-field">
                  <label htmlFor="helius-low-pct">
                    {t("Low-credit alert (%)")}
                  </label>
                  <input
                    id="helius-low-pct"
                    type="number"
                    min={1}
                    max={90}
                    value={heliusLowPct}
                    onChange={(e) => setHeliusLowPct(e.target.value)}
                  />
                </div>
              </div>
              <div className="wt-field">
                <label htmlFor="helius-project-id">
                  {t("Helius Project ID")}
                </label>
                <input
                  id="helius-project-id"
                  type="text"
                  placeholder={t(
                    "Paste Project ID from Helius Project Settings",
                  )}
                  value={heliusProjectId}
                  onChange={(e) => setHeliusProjectId(e.target.value)}
                />
              </div>
              <div className="wt-field">
                <label htmlFor="helius-api-key">{t("Helius API key")}</label>
                <input
                  id="helius-api-key"
                  type="password"
                  placeholder={t("Paste regular Helius API key…")}
                  value={heliusApiKey}
                  onChange={(e) => setHeliusApiKey(e.target.value)}
                />
              </div>
              <div className="wt-dialog-actions">
                {heliusUsage?.configured && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => {
                      setHeliusLabel("");
                      setHeliusProjectId("");
                      setHeliusApiKey("");
                      void (async () => {
                        setBusy(true);
                        try {
                          const run = async (tok?: string) => {
                            setHeliusUsage(
                              await saveHeliusAdminCredentials(
                                core,
                                "",
                                "",
                                tok,
                                { action: "clear" },
                              ),
                            );
                            setNotice(t("Helius RPC credentials cleared"));
                            setHeliusModalOpen(false);
                          };
                          if (runWithStepUp) {
                            await runWithStepUp("rpc", "helius-usage", run);
                          } else {
                            await run();
                          }
                        } finally {
                          setBusy(false);
                        }
                      })();
                    }}
                  >
                    {t("Clear all")}
                  </button>
                )}
                <button
                  type="submit"
                  className="wt-btn-rose-sm"
                  disabled={
                    busy || !heliusProjectId.trim() || !heliusApiKey.trim()
                  }
                >
                  {t("Add Helius Project")}
                </button>
              </div>
            </form>
          </div>
        </Dialog>
      )}

      <div className="wt-wcard">
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Shield size={14} aria-hidden="true" />
            <h3>{t("Per-Engine Solana RPC Quotas")}</h3>
          </div>
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={busy || !heliusQuota}
            onClick={() => void handleSaveAllEngineCaps()}
          >
            {t("Save Engine Caps")}
          </button>
        </div>
        <div className="wt-engine-quota-list">
          {ENGINE_DEFS.map((def) => {
            const bySource = heliusQuota?.bySource ?? {};
            const used =
              def.key === "wallets"
                ? (bySource.wallets ?? 0) + (bySource.balance ?? 0)
                : (bySource[def.key] ?? 0);
            const isPaused = Boolean(
              heliusQuota?.pausedEngines?.includes(def.key),
            );
            const capVal = engineCaps[def.key] ?? "";
            return (
              <div key={def.key} className="wt-engine-quota-row">
                <strong>{t(def.label)}</strong>
                <span className="f-mono wt-wmeta-note">
                  {`${used.toLocaleString()} ${t("credits today")}`}
                  {Number(capVal) > 0
                    ? ` / ${Number(capVal).toLocaleString()}`
                    : ` · ${t("Unlimited")}`}
                </span>
                <input
                  type="number"
                  min={0}
                  step={100}
                  className="wt-engine-cap-input"
                  aria-label={`${t(def.label)} ${t("daily cap")}`}
                  placeholder={t("Unlimited")}
                  value={capVal}
                  onChange={(e) =>
                    setEngineCaps((prev) => ({
                      ...prev,
                      [def.key]: e.target.value,
                    }))
                  }
                />
                <button
                  type="button"
                  className="f-icon-btn"
                  disabled={busy || !heliusQuota}
                  data-tooltip={
                    isPaused ? t("Resume engine") : t("Pause engine")
                  }
                  aria-label={
                    isPaused
                      ? `${t("Resume")} ${t(def.label)}`
                      : `${t("Pause")} ${t(def.label)}`
                  }
                  onClick={() => void handleToggleEnginePause(def.key)}
                >
                  {isPaused ? (
                    <Play size={12} aria-hidden="true" />
                  ) : (
                    <Pause size={12} aria-hidden="true" />
                  )}
                </button>
              </div>
            );
          })}
        </div>
      </div>

      <div className="wt-wcard" data-testid="usage-byok-providers-card">
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Database size={14} aria-hidden="true" />
            <h3>{t("Chart Data Providers")}</h3>
          </div>
        </div>
        <div className="wt-engine-quota-list">
          <div className="wt-engine-quota-row wt-byok-row">
            <strong>GeckoTerminal</strong>
            <span className="f-mono wt-wmeta-note">{t("Default · Free")}</span>
          </div>
          {byokPlugins.map((p) => {
            const guide = getApiProviderGuide(p.id);
            const statusText =
              p.enabled && p.hasApiKey
                ? t("Active")
                : p.hasApiKey
                  ? t("Configured")
                  : t("Off");
            return (
              <div
                key={p.id}
                className="wt-engine-quota-row wt-byok-row"
                data-testid={`byok-provider-${p.id}`}
              >
                <div className="wt-byok-meta">
                  <span className="nws-api-name-row">
                    <strong>{p.name}</strong>
                    {guide && (
                      <span
                        className="wt-help-ico"
                        data-tooltip={t(guide.help)}
                        title={t(guide.help)}
                        aria-label={t(guide.help)}
                      >
                        <CircleHelp size={12} aria-hidden="true" />
                      </span>
                    )}
                    {guide && (
                      <a
                        className="nws-api-key-link"
                        href={guide.docsUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        title={t("Get API key")}
                      >
                        <span>{t("Get API key")}</span>
                        <ExternalLink size={10} aria-hidden="true" />
                      </a>
                    )}
                  </span>
                  <span className="f-mono wt-wmeta-note">
                    {statusText}
                    {p.maskedApiKey ? ` · ${p.maskedApiKey}` : ""}
                    {p.lastStatus === "ready" && (p.lastLatencyMs ?? 0) > 0
                      ? ` · ${p.lastLatencyMs}ms`
                      : p.lastError
                        ? ` · ${p.lastError}`
                        : ""}
                  </span>
                </div>
                <div className="wt-byok-actions">
                  <button
                    type="button"
                    className={`trade-mini-btn ${p.enabled ? "is-selected" : ""}`}
                    disabled={busy}
                    onClick={() => void handleToggleByokProvider(p)}
                  >
                    {p.enabled ? t("Disable") : t("Enable")}
                  </button>
                  <button
                    type="button"
                    className="trade-mini-btn"
                    disabled={busy || !p.hasApiKey}
                    onClick={() => void handleTestByokProvider(p)}
                  >
                    {t("Test")}
                  </button>
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={`${t("Configure")} ${p.name}`}
                    data-tooltip={`${t("Configure")} ${p.name}`}
                    onClick={() => {
                      setByokEditTarget(p);
                      setByokKeyInput("");
                    }}
                  >
                    <KeyRound size={12} aria-hidden="true" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {byokEditTarget && (
        <Dialog
          title={byokEditTarget.name}
          onClose={() => {
            setByokEditTarget(null);
            setByokKeyInput("");
          }}
        >
          <form className="wt-wmodal-stack" onSubmit={handleSaveByokKey}>
            <label className="wt-wfield">
              <span>{t("API Key")}</span>
              <input
                type="password"
                value={byokKeyInput}
                onChange={(e) => setByokKeyInput(e.target.value)}
                placeholder={byokEditTarget.maskedApiKey || t("Enter API key")}
                autoComplete="off"
                autoFocus
                required
              />
            </label>
            <div className="wt-wform-actions">
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={busy || !byokKeyInput.trim()}
              >
                {t("Save")}
              </button>
              {byokEditTarget.hasApiKey && (
                <button
                  type="button"
                  className="trade-danger-btn"
                  disabled={busy}
                  onClick={() => void handleClearByokKey()}
                >
                  {t("Clear Key")}
                </button>
              )}
            </div>
          </form>
        </Dialog>
      )}

      <div className="wt-wcard">
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Shield size={14} aria-hidden="true" />
            <h3>{t("RPC Quotas")}</h3>
          </div>
        </div>
        <ServiceQuotasSection
          core={core}
          category="data_api"
          serviceIds={["helius", "evm_rpc"]}
          compact
          t={t}
        />
      </div>

      <div className="wt-wcard">
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Activity size={14} aria-hidden="true" />
            <h3>{t("Chart & Market API Quotas")}</h3>
          </div>
        </div>
        <ServiceQuotasSection
          core={core}
          category="data_api"
          serviceIds={[
            "geckoterminal",
            "dexscreener",
            "birdeye",
            "coingecko_pro",
            "mobula",
            "jupiter",
          ]}
          compact
          t={t}
        />
      </div>
    </section>
  );
}
