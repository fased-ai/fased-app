import "./settings-modal.css";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import {
  clearModelManifestV2,
  getMCPDiscovery,
  getModelManifestV2,
  saveModelManifestV2,
} from "../agents/agents-v2-api";
import type {
  MCPDiscovery,
  ModelManifestStatus,
} from "../agents/agents-v2-types";
import {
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
} from "../icons";
import { AppearanceSettings, useUI } from "../ui-preferences";
import { resolveMcpDisplayOrigin } from "../desktop-runtime";
import {
  useWorkspace,
  useWorkspaceDrafts,
  type SettingsTab,
} from "../workspace";
import { InstanceSummary, RemoteConnection } from "./InstanceConnection";
import { Dialog } from "./shared";

const AIConnectionSettings = lazy(() =>
  import("../pages/AIConnection").then((m) => ({
    default: m.AIConnectionSettings,
  })),
);
const AgentProfileSettings = lazy(() =>
  import("../pages/AgentProfileSettings").then((m) => ({
    default: m.AgentProfileSettings,
  })),
);
const ApplicationUpdatesPanel = lazy(() =>
  import("./ApplicationUpdatesPanel").then((m) => ({
    default: m.ApplicationUpdatesPanel,
  })),
);
const LocalMcpAccessSection = lazy(() =>
  import("./LocalMcpAccessSection").then((m) => ({
    default: m.LocalMcpAccessSection,
  })),
);
const ConnectAgentModal = lazy(() =>
  import("./ConnectAgentModal").then((m) => ({
    default: m.ConnectAgentModal,
  })),
);
const DataPluginsPanel = lazy(() =>
  import("./DataPluginsPanel").then((m) => ({
    default: m.DataPluginsPanel,
  })),
);
const IntegrationsPanel = lazy(() =>
  import("./IntegrationsPanel").then((m) => ({
    default: m.IntegrationsPanel,
  })),
);
const NotificationsPanel = lazy(() =>
  import("./NotificationsPanel").then((m) => ({
    default: m.NotificationsPanel,
  })),
);
const PasskeysSettingsSection = lazy(() =>
  import("./PasskeysSettingsSection").then((m) => ({
    default: m.PasskeysSettingsSection,
  })),
);
const RemoteDevices = lazy(() =>
  import("./RemoteDevices").then((m) => ({
    default: m.RemoteDevices,
  })),
);
const ActiveSessionsCard = lazy(() =>
  import("./RemoteDevices").then((m) => ({
    default: m.ActiveSessionsCard,
  })),
);
const ServiceQuotasSection = lazy(() =>
  import("./ServiceQuotasSection").then((m) => ({
    default: m.ServiceQuotasSection,
  })),
);
const UpdateStatusPanel = lazy(() =>
  import("./UpdateStatusPanel").then((m) => ({
    default: m.UpdateStatusPanel,
  })),
);
const SystemAdminPanel = lazy(() =>
  import("./SystemAdminPanel").then((m) => ({
    default: m.SystemAdminPanel,
  })),
);

const SETTINGS_TABS: {
  id: SettingsTab;
  label: string;
  icon: typeof SlidersHorizontal;
  readyOnly?: boolean;
}[] = [
  { id: "general", label: "General", icon: SlidersHorizontal },
  { id: "providers", label: "AI Providers", icon: Plug, readyOnly: true },
  { id: "agents", label: "Agents", icon: Bot, readyOnly: true },
  { id: "data", label: "Data & APIs", icon: Database, readyOnly: true },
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
    settingsModalTab,
    settingsDataSubTab,
    openSettingsModal,
    closeSettingsModal,
    navigate,
    setShortcutsOpen,
  } = useWorkspace();
  const { setAgentSettingsDrafts } = useWorkspaceDrafts();

  const [activeTab, setActiveTab] = useState<SettingsTab>(
    settingsModalTab ?? "general",
  );
  const paneRef = useRef<HTMLDivElement>(null);
  const tabsNavRef = useRef<HTMLElement>(null);
  const [mcp, setMcp] = useState<MCPDiscovery | null>(null);
  const [mcpCopied, setMcpCopied] = useState(false);
  const [connectAgentOpen, setConnectAgentOpen] = useState(false);
  const [manifest, setManifest] = useState<ModelManifestStatus | null>(null);
  const [manifestUrl, setManifestUrl] = useState("");
  const [manifestBusy, setManifestBusy] = useState(false);
  const [manifestError, setManifestError] = useState("");
  const [updateRecoveryOpen, setUpdateRecoveryOpen] = useState(false);
  const [sessionLockBusy, setSessionLockBusy] = useState(false);
  const [sessionLockError, setSessionLockError] = useState("");
  const [pwFormOpen, setPwFormOpen] = useState(false);
  const [pwChangeOpen, setPwChangeOpen] = useState(false);
  const [currentOwnerPw, setCurrentOwnerPw] = useState("");
  const [newOwnerPw, setNewOwnerPw] = useState("");
  const [confirmOwnerPw, setConfirmOwnerPw] = useState("");
  const [pwBusy, setPwBusy] = useState(false);
  const [pwError, setPwError] = useState("");
  const [pwSaved, setPwSaved] = useState(false);
  const minOwnerPwLen = core.connection?.location === "remote" ? 8 : 6;

  useEffect(() => {
    if (paneRef.current) {
      paneRef.current.scrollTop = 0;
    }
    const activeBtn = tabsNavRef.current?.querySelector<HTMLButtonElement>(
      'button[aria-current="page"]',
    );
    activeBtn?.scrollIntoView?.({ inline: "nearest", block: "nearest" });
  }, [activeTab]);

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
          <nav ref={tabsNavRef} className="settings-modal-tabs">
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

        <div ref={paneRef} className="settings-modal-pane">
          <Suspense fallback={<p role="status">{t("Loading")}</p>}>
            {activeTab === "general" && (
              <>
                <div className="settings-modal-card">
                  <AppearanceSettings
                    onOpenShortcuts={() => {
                      closeSettingsModal();
                      setShortcutsOpen(true);
                    }}
                  />
                </div>
                {core.mode === "ready" && (
                  <div className="settings-modal-card">
                    <div className="settings-modal-row">
                      <strong>{t("Session Auto-Lock")}</strong>
                      <div className="settings-actions">
                        <span className="pill">
                          {core.sessionAutoLockMinutes === 0
                            ? t("Never")
                            : core.sessionAutoLockMinutes >= 60 &&
                                core.sessionAutoLockMinutes % 60 === 0
                              ? `${core.sessionAutoLockMinutes / 60}h`
                              : `${core.sessionAutoLockMinutes}m`}
                        </span>
                        {core.passwordAvailable && (
                          <button
                            type="button"
                            className="secondary"
                            disabled={core.saving}
                            data-testid="settings-lock-now-btn"
                            onClick={() => {
                              closeSettingsModal();
                              void core.lockNow();
                            }}
                          >
                            {t("Lock now")}
                          </button>
                        )}
                      </div>
                    </div>
                    <div
                      className="segmented-control"
                      role="group"
                      aria-label={t("Session Auto-Lock")}
                    >
                      {(
                        [
                          [15, "15m"],
                          [30, "30m"],
                          [60, "1h"],
                          [120, "2h"],
                          [480, "8h"],
                          [1440, "24h"],
                          [0, "Never"],
                        ] as const
                      ).map(([mins, label]) => (
                        <button
                          key={mins}
                          type="button"
                          disabled={sessionLockBusy}
                          aria-pressed={core.sessionAutoLockMinutes === mins}
                          onClick={() => {
                            setSessionLockBusy(true);
                            setSessionLockError("");
                            void core
                              .updateSessionAutoLock(mins)
                              .catch((err) =>
                                setSessionLockError(
                                  err instanceof Error
                                    ? err.message
                                    : "Failed to update session auto-lock",
                                ),
                              )
                              .finally(() => setSessionLockBusy(false));
                          }}
                        >
                          {mins === 0 ? t(label) : label}
                        </button>
                      ))}
                    </div>
                    <p className="field-note">
                      {t(
                        "Locks the browser UI only. Background mining, auto-reveal, auto-claim, and tasks keep running.",
                      )}
                    </p>
                    {sessionLockError && (
                      <p className="field-error" role="alert">
                        {sessionLockError}
                      </p>
                    )}
                  </div>
                )}
                {core.mode === "ready" && (
                  <div
                    className="settings-modal-card"
                    data-testid="owner-password-settings-card"
                  >
                    <div className="settings-modal-row">
                      <strong>{t("Owner Password")}</strong>
                      <div className="settings-actions">
                        <span className="pill">
                          {core.passwordAvailable ? t("Set") : t("Not set")}
                        </span>
                        {core.passwordAvailable && !pwChangeOpen && (
                          <button
                            type="button"
                            className="secondary"
                            data-testid="owner-password-change-btn"
                            onClick={() => {
                              setPwError("");
                              setPwSaved(false);
                              setCurrentOwnerPw("");
                              setNewOwnerPw("");
                              setConfirmOwnerPw("");
                              setPwChangeOpen(true);
                            }}
                          >
                            {t("Change password")}
                          </button>
                        )}
                      </div>
                    </div>
                    {core.passwordAvailable ? (
                      pwChangeOpen ? (
                        <form
                          className="settings-form-stack"
                          data-testid="owner-password-change-form"
                          onSubmit={(e) => {
                            e.preventDefault();
                            setPwError("");
                            setPwSaved(false);
                            if (newOwnerPw.length < minOwnerPwLen) {
                              setPwError(
                                minOwnerPwLen >= 8
                                  ? t("Use at least 8 characters.")
                                  : t("Use at least 6 characters."),
                              );
                              return;
                            }
                            if (newOwnerPw !== confirmOwnerPw) {
                              setPwError(t("Passwords do not match."));
                              return;
                            }
                            setPwBusy(true);
                            void core
                              .changeOwnerPassword(currentOwnerPw, newOwnerPw)
                              .then(() => {
                                setCurrentOwnerPw("");
                                setNewOwnerPw("");
                                setConfirmOwnerPw("");
                                setPwChangeOpen(false);
                                setPwSaved(true);
                              })
                              .catch((err) =>
                                setPwError(
                                  err instanceof Error
                                    ? err.message
                                    : t("Failed to change owner password."),
                                ),
                              )
                              .finally(() => setPwBusy(false));
                          }}
                        >
                          <label htmlFor="settings-owner-password-current">
                            {t("Current password")}
                          </label>
                          <input
                            id="settings-owner-password-current"
                            type="password"
                            autoFocus
                            autoComplete="current-password"
                            required
                            maxLength={1024}
                            value={currentOwnerPw}
                            onChange={(e) => {
                              setCurrentOwnerPw(e.target.value);
                              setPwError("");
                            }}
                          />
                          <label htmlFor="settings-owner-password-new">
                            {t("New owner password")}
                          </label>
                          <input
                            id="settings-owner-password-new"
                            type="password"
                            autoComplete="new-password"
                            minLength={minOwnerPwLen}
                            maxLength={1024}
                            required
                            value={newOwnerPw}
                            onChange={(e) => {
                              setNewOwnerPw(e.target.value);
                              setPwError("");
                            }}
                          />
                          <label htmlFor="settings-owner-password-new-confirm">
                            {t("Confirm Owner Password")}
                          </label>
                          <input
                            id="settings-owner-password-new-confirm"
                            type="password"
                            autoComplete="new-password"
                            minLength={minOwnerPwLen}
                            maxLength={1024}
                            required
                            value={confirmOwnerPw}
                            onChange={(e) => {
                              setConfirmOwnerPw(e.target.value);
                              setPwError("");
                            }}
                          />
                          {pwError && (
                            <p className="field-error" role="alert">
                              {pwError}
                            </p>
                          )}
                          <div className="settings-actions">
                            <button
                              type="submit"
                              className="primary"
                              disabled={pwBusy}
                            >
                              {pwBusy ? t("Saving…") : t("Change password")}
                            </button>
                            <button
                              type="button"
                              className="secondary"
                              disabled={pwBusy}
                              onClick={() => {
                                setPwChangeOpen(false);
                                setCurrentOwnerPw("");
                                setNewOwnerPw("");
                                setConfirmOwnerPw("");
                                setPwError("");
                              }}
                            >
                              {t("Cancel")}
                            </button>
                          </div>
                        </form>
                      ) : (
                        <p className="field-note">
                          {t(
                            "Protects Fased unlock, Passkey enrollment, and wallet custody.",
                          )}
                        </p>
                      )
                    ) : !pwFormOpen ? (
                      <div className="settings-actions">
                        <p className="field-note">
                          {t(
                            "Set an Owner Password to protect unlock and wallet custody.",
                          )}
                        </p>
                        <button
                          type="button"
                          className="secondary"
                          onClick={() => {
                            setPwError("");
                            setPwSaved(false);
                            setPwFormOpen(true);
                          }}
                        >
                          {t("Set password")}
                        </button>
                      </div>
                    ) : (
                      <form
                        className="settings-form-stack"
                        onSubmit={(e) => {
                          e.preventDefault();
                          setPwError("");
                          setPwSaved(false);
                          if (newOwnerPw.length < minOwnerPwLen) {
                            setPwError(
                              minOwnerPwLen >= 8
                                ? t("Use at least 8 characters.")
                                : t("Use at least 6 characters."),
                            );
                            return;
                          }
                          if (newOwnerPw !== confirmOwnerPw) {
                            setPwError(t("Passwords do not match."));
                            return;
                          }
                          setPwBusy(true);
                          void core
                            .setOwnerPassword(newOwnerPw)
                            .then(() => {
                              setNewOwnerPw("");
                              setConfirmOwnerPw("");
                              setPwFormOpen(false);
                              setPwSaved(true);
                            })
                            .catch((err) =>
                              setPwError(
                                err instanceof Error
                                  ? err.message
                                  : t("Failed to set owner password."),
                              ),
                            )
                            .finally(() => setPwBusy(false));
                        }}
                      >
                        <label htmlFor="settings-owner-password">
                          {t("New owner password")}
                        </label>
                        <input
                          id="settings-owner-password"
                          type="password"
                          autoComplete="new-password"
                          minLength={minOwnerPwLen}
                          maxLength={1024}
                          required
                          value={newOwnerPw}
                          onChange={(e) => {
                            setNewOwnerPw(e.target.value);
                            setPwError("");
                          }}
                        />
                        <label htmlFor="settings-owner-password-confirm">
                          {t("Confirm Owner Password")}
                        </label>
                        <input
                          id="settings-owner-password-confirm"
                          type="password"
                          autoComplete="new-password"
                          minLength={minOwnerPwLen}
                          maxLength={1024}
                          required
                          value={confirmOwnerPw}
                          onChange={(e) => {
                            setConfirmOwnerPw(e.target.value);
                            setPwError("");
                          }}
                        />
                        {pwError && (
                          <p className="field-error" role="alert">
                            {pwError}
                          </p>
                        )}
                        <div className="settings-actions">
                          <button
                            type="submit"
                            className="primary"
                            disabled={pwBusy}
                          >
                            {pwBusy ? t("Saving…") : t("Set password")}
                          </button>
                          <button
                            type="button"
                            className="secondary"
                            disabled={pwBusy}
                            onClick={() => {
                              setPwFormOpen(false);
                              setPwError("");
                            }}
                          >
                            {t("Cancel")}
                          </button>
                        </div>
                      </form>
                    )}
                    {pwSaved && (
                      <p className="field-note">{t("Owner Password saved.")}</p>
                    )}
                  </div>
                )}
                {core.mode === "ready" && (
                  <PasskeysSettingsSection core={core} t={t} />
                )}
              </>
            )}

            {activeTab === "providers" && core.mode === "ready" && (
              <>
                <AIConnectionSettings embedded />
                <ServiceQuotasSection
                  core={core}
                  category="ai_provider"
                  t={t}
                />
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
                        if (agents.activeProfile) {
                          const key = `${core.instanceId}:${agents.profileId}`;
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
                {agents.activeProfile ? (
                  <AgentProfileSettings key={agents.profileId} embedded />
                ) : (
                  <p role="status">{t("Loading")}</p>
                )}
                <LocalMcpAccessSection core={core} />
              </>
            )}

            {activeTab === "data" && core.mode === "ready" && (
              <DataPluginsPanel
                initialSubTab={settingsDataSubTab}
                onOpenWalletsUsage={() => {
                  closeSettingsModal();
                  navigate("wallets/usage");
                }}
              />
            )}

            {activeTab === "instance" && (
              <>
                <div className="settings-modal-card">
                  <InstanceSummary />
                  <RemoteConnection />
                </div>
                <ActiveSessionsCard />
                <RemoteDevices />
              </>
            )}

            {activeTab === "notifications" && core.mode === "ready" && (
              <NotificationsPanel />
            )}

            {activeTab === "updates" && (
              <>
                <ApplicationUpdatesPanel />
                <details
                  className="update-settings"
                  open={updateRecoveryOpen}
                  onToggle={(e) => setUpdateRecoveryOpen(e.currentTarget.open)}
                >
                  <summary>{t("Updates & recovery")}</summary>
                  {updateRecoveryOpen && core.mode === "ready" && (
                    <UpdateStatusPanel />
                  )}
                </details>
              </>
            )}

            {activeTab === "diagnostics" && core.mode === "ready" && (
              <>
                {connectAgentOpen && (
                  <ConnectAgentModal
                    open={connectAgentOpen}
                    core={core}
                    onClose={() => setConnectAgentOpen(false)}
                  />
                )}

                <SystemAdminPanel />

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
                          <dd className="mono">
                            {manifest.sha256.slice(0, 12)}
                          </dd>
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
                        window.dispatchEvent(
                          new Event("ai-connection-changed"),
                        );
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
          </Suspense>
        </div>
      </div>
    </Dialog>
  );
}
