import "./settings-modal.css";
import { useEffect, useState } from "react";
import {
  clearModelManifestV2,
  getMCPDiscovery,
  getModelManifestV2,
  saveModelManifestV2,
  type MCPDiscovery,
  type ModelManifestStatus,
} from "../agents-v2";
import {
  ArrowRight,
  Bell,
  Bot,
  Check,
  Copy,
  Database,
  Monitor,
  Plug,
  RefreshCw,
  Server,
  SlidersHorizontal,
  Sparkles,
} from "../icons";
import { providerNames, type Provider } from "../state";
import { AppearanceSettings, useUI } from "../ui-preferences";
import { resolveMcpDisplayOrigin } from "../desktop-runtime";
import { useWorkspace, type SettingsTab } from "../workspace";
import { AIConnectionSettings } from "../pages/AIConnection";
import { AgentProfileSettings } from "../pages/AgentProfileSettings";
import { ApplicationUpdatesPanel } from "./ApplicationUpdatesPanel";
import { CloudSettingsPanel } from "./CloudSettingsPanel";
import { ConnectAgentModal } from "./ConnectAgentModal";
import { DataPluginsPanel } from "./DataPluginsPanel";
import { InstanceSummary, RemoteConnection } from "./InstanceConnection";
import { IntegrationsPanel } from "./IntegrationsPanel";
import { NotificationsPanel } from "./NotificationsPanel";
import { PasskeysSettingsSection } from "./PasskeysSettingsSection";
import { RemoteDevices } from "./RemoteDevices";
import { ServiceQuotasSection } from "./ServiceQuotasSection";
import { UpdateStatusPanel } from "./UpdateStatusPanel";
import { Dialog } from "./shared";

const SETTINGS_TABS: {
  id: SettingsTab;
  label: string;
  icon: typeof SlidersHorizontal;
  readyOnly?: boolean;
}[] = [
  { id: "general", label: "General", icon: SlidersHorizontal },
  { id: "providers", label: "AI Providers", icon: Plug, readyOnly: true },
  { id: "agents", label: "Agents", icon: Bot },
  { id: "data", label: "Data & Feeds", icon: Database, readyOnly: true },
  { id: "cloud", label: "Cloud & API", icon: Sparkles, readyOnly: true },
  { id: "notifications", label: "Notifications", icon: Bell, readyOnly: true },
  { id: "instance", label: "Connection", icon: Server },
  { id: "updates", label: "Updates", icon: RefreshCw },
  { id: "diagnostics", label: "System", icon: Monitor, readyOnly: true },
];

export function SettingsModal() {
  const { t } = useUI();
  const {
    core,
    agents,
    state,
    dispatch,
    profile,
    settingsModalTab,
    openSettingsModal,
    closeSettingsModal,
    setAgentSettingsDrafts,
    setSetupOpen,
    setResetOpen,
  } = useWorkspace();

  const [activeTab, setActiveTab] = useState<SettingsTab>(
    settingsModalTab ?? "general",
  );
  const [mcp, setMcp] = useState<MCPDiscovery | null>(null);
  const [mcpCopied, setMcpCopied] = useState(false);
  const [connectAgentOpen, setConnectAgentOpen] = useState(false);
  const [manifest, setManifest] = useState<ModelManifestStatus | null>(null);
  const [manifestUrl, setManifestUrl] = useState("");
  const [manifestBusy, setManifestBusy] = useState(false);
  const [manifestError, setManifestError] = useState("");

  useEffect(() => {
    if (!settingsModalTab) return;
    const targetMeta = SETTINGS_TABS.find((tab) => tab.id === settingsModalTab);
    if (
      targetMeta?.readyOnly &&
      core.mode !== "ready" &&
      core.mode !== "loading"
    ) {
      setActiveTab("general");
    } else {
      setActiveTab(settingsModalTab);
    }
  }, [settingsModalTab, core.mode]);

  useEffect(() => {
    if (
      !settingsModalTab ||
      activeTab !== "diagnostics" ||
      core.mode !== "ready"
    ) {
      return;
    }
    let cancelled = false;
    void Promise.allSettled([
      getMCPDiscovery(core),
      getModelManifestV2(core),
    ]).then(([mcpRes, manifestRes]) => {
      if (cancelled) return;
      if (mcpRes.status === "fulfilled") setMcp(mcpRes.value);
      if (manifestRes.status === "fulfilled") setManifest(manifestRes.value);
    });
    return () => {
      cancelled = true;
    };
  }, [settingsModalTab, activeTab, core]);

  if (!settingsModalTab) return null;

  const availableTabs = SETTINGS_TABS.filter(
    (tab) => !tab.readyOnly || core.mode === "ready",
  );
  const currentTabMeta =
    SETTINGS_TABS.find((tab) => tab.id === activeTab) ?? SETTINGS_TABS[0];

  function selectTab(id: SettingsTab) {
    setActiveTab(id);
    openSettingsModal(id);
  }

  return (
    <Dialog
      wide
      className="settings-modal"
      title={`${t("Settings")} / ${t(currentTabMeta.label)}`}
      onClose={closeSettingsModal}
    >
      <div className="settings-modal-layout">
        <aside className="settings-modal-nav" aria-label={t("Settings")}>
          <nav className="settings-modal-tabs">
            {availableTabs.map((tab) => (
              <button
                key={tab.id}
                type="button"
                aria-current={activeTab === tab.id ? "page" : undefined}
                onClick={() => selectTab(tab.id)}
              >
                <tab.icon size={15} aria-hidden="true" />
                <span>{t(tab.label)}</span>
              </button>
            ))}
          </nav>
        </aside>

        <div className="settings-modal-pane">
          {activeTab === "general" && (
            <>
              <div className="settings-modal-card">
                <AppearanceSettings />
              </div>
              {core.mode === "ready" && (
                <PasskeysSettingsSection core={core} t={t} />
              )}
              <div
                className="settings-modal-card"
                data-testid="privacy-zero-telemetry-card"
              >
                <div className="settings-modal-row">
                  <strong>{t("Privacy & Zero Telemetry")}</strong>
                  <span className="pill">{t("Local-first")}</span>
                </div>
                <dl className="settings-detail-kv">
                  <div>
                    <dt>{t("Background telemetry")}</dt>
                    <dd className="mono">{t("Off (0 beacons)")}</dd>
                  </div>
                  <div>
                    <dt>{t("Market & task storage")}</dt>
                    <dd className="mono">{t("Local SQLite only")}</dd>
                  </div>
                  <div>
                    <dt>{t("Wallet custody")}</dt>
                    <dd className="mono">
                      {t("Isolated signer & OS keychain")}
                    </dd>
                  </div>
                  <div>
                    <dt>{t("Cloud & News relays")}</dt>
                    <dd className="mono">{t("Opt-in only")}</dd>
                  </div>
                </dl>
              </div>
            </>
          )}

          {activeTab === "providers" && core.mode === "ready" && (
            <>
              <AIConnectionSettings embedded />
              <ServiceQuotasSection core={core} category="ai_provider" t={t} />
            </>
          )}

          {activeTab === "agents" && core.mode === "ready" && (
            <>
              {agents.error && (
                <p className="storage-warning" role="alert">
                  {agents.error}{" "}
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => {
                      if (agents.view) {
                        const key = `${core.instanceId}:${agents.view.profileId}`;
                        setAgentSettingsDrafts((drafts) => {
                          if (!drafts.has(key)) return drafts;
                          const next = new Map(drafts);
                          next.delete(key);
                          return next;
                        });
                      }
                      void agents.refresh().catch(() => {});
                    }}
                  >
                    {t("Refresh records")}
                  </button>
                </p>
              )}
              {agents.view ? (
                <AgentProfileSettings
                  key={agents.view.profileId}
                  view={agents.view}
                  embedded
                />
              ) : (
                <p role="status">{t("Loading")}</p>
              )}
            </>
          )}

          {activeTab === "agents" && core.mode !== "ready" && (
            <div className="agent-settings-workspace is-embedded">
              <nav
                className="panel agent-profile-list"
                aria-label={t("Agents")}
              >
                {state.profiles.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    aria-pressed={item.id === profile.id}
                    onClick={() => dispatch({ type: "profile", id: item.id })}
                  >
                    <span className="avatar small" aria-hidden="true">
                      {item.initials}
                    </span>
                    <span>{item.name}</span>
                  </button>
                ))}
              </nav>
              <section className="panel" aria-label={t("Agent settings")}>
                <div className="panel-heading">
                  <h2>{profile.name}</h2>
                </div>
                <div className="settings-body">
                  <label htmlFor="preview-profile-provider">
                    {t("Provider")}
                  </label>
                  <select
                    id="preview-profile-provider"
                    aria-label={t("Provider")}
                    value={profile.provider}
                    onChange={(e) =>
                      dispatch({
                        type: "provider",
                        provider: e.target.value as Provider,
                      })
                    }
                  >
                    {Object.entries(providerNames).map(([id, name]) => (
                      <option key={id} value={id}>
                        {name}
                      </option>
                    ))}
                  </select>
                </div>
              </section>
            </div>
          )}

          {activeTab === "data" && core.mode === "ready" && (
            <>
              <DataPluginsPanel />
              <ServiceQuotasSection core={core} category="data_api" t={t} />
            </>
          )}

          {activeTab === "cloud" && core.mode === "ready" && (
            <CloudSettingsPanel core={core} />
          )}

          {activeTab === "instance" && (
            <>
              <div className="settings-modal-card">
                <InstanceSummary />
                <RemoteConnection />
                <div className="agent-actions">
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => {
                      closeSettingsModal();
                      setSetupOpen(true);
                    }}
                  >
                    <span>
                      {core.mode === "ready" ? t("Setup") : t("Review setup")}
                    </span>
                    <ArrowRight size={14} />
                  </button>
                </div>
              </div>
              <RemoteDevices />
              {core.mode !== "ready" && (
                <div className="settings-modal-card">
                  <strong>{t("Browser demo data")}</strong>
                  <div className="agent-actions">
                    <button
                      type="button"
                      className="secondary danger"
                      onClick={() => {
                        closeSettingsModal();
                        setResetOpen(true);
                      }}
                    >
                      {t("Reset prototype")}
                    </button>
                  </div>
                </div>
              )}
            </>
          )}

          {activeTab === "notifications" && core.mode === "ready" && (
            <NotificationsPanel />
          )}

          {activeTab === "updates" && (
            <>
              <ApplicationUpdatesPanel />
              <details className="update-settings">
                <summary>{t("Updates & recovery")}</summary>
                <UpdateStatusPanel />
              </details>
            </>
          )}

          {activeTab === "diagnostics" && core.mode === "ready" && (
            <>
              <ConnectAgentModal
                open={connectAgentOpen}
                core={core}
                onClose={() => setConnectAgentOpen(false)}
              />
              <div className="settings-modal-card">
                <dl className="settings-detail-kv">
                  <div>
                    <dt>{t("Saved deployment preference")}</dt>
                    <dd data-testid="saved-deployment-preference">
                      {state.setup.host === "vps" ? t("Remote") : t("Local")}
                    </dd>
                  </div>
                </dl>
              </div>

              <div className="settings-modal-card">
                <div className="settings-modal-row">
                  <strong>{t("MCP endpoint")}</strong>
                  <div className="mcp-connect-badges">
                    <span className="pill">{t("Read & draft")}</span>
                    <button
                      type="button"
                      className="secondary"
                      data-testid="system-connect-agent-btn"
                      onClick={() => setConnectAgentOpen(true)}
                    >
                      <Plug size={12} aria-hidden="true" />
                      <span>{t("Connect Agent")}</span>
                    </button>
                  </div>
                </div>
                <div className="settings-endpoint-row">
                  <code className="mono">
                    {`${resolveMcpDisplayOrigin(window.location.href)}${mcp?.endpoint ?? "/api/v1/mcp"}`}
                  </code>
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => {
                      const target = `${resolveMcpDisplayOrigin(window.location.href)}${mcp?.endpoint ?? "/api/v1/mcp"}`;
                      void navigator.clipboard?.writeText(target);
                      setMcpCopied(true);
                      setTimeout(() => setMcpCopied(false), 1200);
                    }}
                  >
                    {mcpCopied ? <Check size={13} /> : <Copy size={13} />}
                    <span>{mcpCopied ? t("Copied") : t("Copy")}</span>
                  </button>
                </div>
                {mcp && (
                  <dl className="settings-detail-kv">
                    <div>
                      <dt>{t("Tools")}</dt>
                      <dd>{mcp.toolCount}</dd>
                    </div>
                    <div>
                      <dt>{t("Resources")}</dt>
                      <dd>{mcp.resourceCount}</dd>
                    </div>
                  </dl>
                )}
              </div>

              <div className="settings-modal-card">
                <div className="settings-modal-row">
                  <strong>{t("Model manifest")}</strong>
                  <span className="pill">
                    {manifest?.loaded
                      ? t("{count} models", { count: manifest.modelCount })
                      : t("Built-in")}
                  </span>
                </div>
                {manifest?.loaded && (
                  <dl className="settings-detail-kv">
                    {manifest.source && (
                      <div>
                        <dt>{t("Source")}</dt>
                        <dd>{manifest.source}</dd>
                      </div>
                    )}
                    {manifest.sha256 && (
                      <div>
                        <dt>{t("SHA-256")}</dt>
                        <dd className="mono">{manifest.sha256.slice(0, 12)}</dd>
                      </div>
                    )}
                  </dl>
                )}
                <form
                  className="settings-inline-form"
                  onSubmit={async (e) => {
                    e.preventDefault();
                    const rawUrl = manifestUrl.trim();
                    if (!rawUrl || manifestBusy) return;
                    setManifestBusy(true);
                    setManifestError("");
                    try {
                      const updated = await saveModelManifestV2(core, {
                        url: rawUrl,
                      });
                      setManifest(updated);
                      setManifestUrl("");
                      window.dispatchEvent(new Event("ai-connection-changed"));
                    } catch (err) {
                      setManifestError(
                        err instanceof Error
                          ? err.message
                          : "Could not import model manifest",
                      );
                    } finally {
                      setManifestBusy(false);
                    }
                  }}
                >
                  <input
                    type="url"
                    aria-label={t("Manifest URL")}
                    placeholder={t("Manifest URL")}
                    value={manifestUrl}
                    disabled={manifestBusy}
                    onChange={(e) => setManifestUrl(e.target.value)}
                  />
                  <button
                    type="submit"
                    className="primary"
                    disabled={manifestBusy || !manifestUrl.trim()}
                  >
                    {t("Import")}
                  </button>
                  {manifest?.loaded && (
                    <button
                      type="button"
                      className="secondary"
                      disabled={manifestBusy}
                      onClick={async () => {
                        setManifestBusy(true);
                        setManifestError("");
                        try {
                          const updated = await clearModelManifestV2(core);
                          setManifest(updated);
                          window.dispatchEvent(
                            new Event("ai-connection-changed"),
                          );
                        } catch (err) {
                          setManifestError(
                            err instanceof Error
                              ? err.message
                              : "Could not clear model manifest",
                          );
                        } finally {
                          setManifestBusy(false);
                        }
                      }}
                    >
                      {t("Clear")}
                    </button>
                  )}
                </form>
                {manifestError && <p role="alert">{manifestError}</p>}
              </div>

              <IntegrationsPanel />
            </>
          )}
        </div>
      </div>
    </Dialog>
  );
}
