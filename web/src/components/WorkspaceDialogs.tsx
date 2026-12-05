import { useAIConnection } from "../ai-connection";
import { AIModelPicker } from "../pages/AIConnectionPickers";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { useUI } from "../ui-preferences";
import { InstanceSummary, RemoteConnection } from "./InstanceConnection";
import { ArrowRight, CheckCheck, Plus } from "../icons";
import { isProvider } from "../state";
import { Dialog } from "../components/shared";
import { useWorkspace } from "../workspace";

const SettingsModal = lazy(() =>
  import("./SettingsModal").then((m) => ({ default: m.SettingsModal })),
);
export function WorkspaceDialogs() {
  const { t: uiText } = useUI();
  const {
    state,
    core,
    agents,
    setupOpen,
    setSetupOpen,
    settingsModalTab,
    openSettingsModal,
    closeSettingsModal,
    providersOpen,
    setProvidersOpen,
    noticesOpen,
    setNoticesOpen,
    liveNotices,
    markAllLiveNoticesRead,
    markLiveNoticeRead,
    profileOpen,
    setProfileOpen,
    profileName,
    setProfileName,
    navigate,
  } = useWorkspace();
  const connected = core.mode === "ready";
  const { view: connections, refresh: refreshConnections } = useAIConnection();
  const [newAccount, setNewAccount] = useState("");
  const [newModel, setNewModel] = useState("");
  const [instructions, setInstructions] = useState("");
  const [resumeAgent, setResumeAgent] = useState(false);
  const [resumeAgentsTab, setResumeAgentsTab] = useState(false);
  const [creationReady, setCreationReady] = useState(false);
  const accounts =
    connections?.connections ?? (connections?.ref ? [connections] : []);
  const account = accounts.find((item) => item.ref === newAccount);
  const accountProvider = account?.provider;
  const creationProvider =
    isProvider(accountProvider) && accountProvider !== "none"
      ? accountProvider
      : undefined;
  const modelReady =
    !!creationProvider &&
    account?.catalog?.models.some(
      (item) =>
        item.id === newModel &&
        item.connectionRef === newAccount &&
        item.selectable,
    );
  const visitedProviders = useRef(false);
  useEffect(() => {
    let active = true;
    setCreationReady(false);
    if (profileOpen && connected) {
      // CLI account changes and finished replies may advance the workspace.
      // Read both snapshots before enabling creation; keep the owner's draft.
      void Promise.all([refreshConnections(), agents.refresh()])
        .then(([connections]) => {
          if (active && connections) setCreationReady(true);
        })
        .catch(() => {});
    }
    return () => {
      active = false;
    };
  }, [profileOpen, connected, refreshConnections, agents.refresh]);
  useEffect(() => {
    if (providersOpen) visitedProviders.current = true;
    else if (visitedProviders.current) {
      visitedProviders.current = false;
      if (resumeAgent) {
        setResumeAgent(false);
        if (resumeAgentsTab) {
          setResumeAgentsTab(false);
          openSettingsModal("agents");
        }
        setProfileOpen(true);
        void refreshConnections();
      }
    }
  }, [
    providersOpen,
    resumeAgent,
    resumeAgentsTab,
    openSettingsModal,
    refreshConnections,
    setProfileOpen,
  ]);
  return (
    <>
      {settingsModalTab && (
        <Suspense fallback={null}>
          <SettingsModal />
        </Suspense>
      )}
      {setupOpen && (
        <Dialog title={uiText("Instance")} onClose={() => setSetupOpen(false)}>
          <div className="settings-body">
            <InstanceSummary />
            <RemoteConnection />
            <div className="agent-actions">
              <button
                className="secondary"
                onClick={() => {
                  setSetupOpen(false);
                  setProvidersOpen(true);
                }}
              >
                {uiText("Providers")}
              </button>
              <button
                className="secondary"
                onClick={() => {
                  setSetupOpen(false);
                  navigate("agents/settings");
                }}
              >
                {uiText("Agents")}
              </button>
              <button
                className="secondary"
                onClick={() => {
                  setSetupOpen(false);
                  navigate("wallets/accounts");
                }}
              >
                {uiText("Wallets")}
              </button>
            </div>
            {core.error && (
              <p className="wt-notice-err" role="alert">
                {core.error}
              </p>
            )}
            <button
              className="primary"
              disabled={core.saving}
              onClick={async () => {
                if (await core.updateSetup({ complete: true, step: 3 })) {
                  setSetupOpen(false);
                  navigate("chat");
                }
              }}
            >
              {uiText("Open Chat ")}
              <ArrowRight size={14} />
            </button>
          </div>
        </Dialog>
      )}
      {noticesOpen && (
        <Dialog
          title={uiText("Notification inbox")}
          onClose={() => setNoticesOpen(false)}
        >
          <div className="notice-tools">
            <button
              className="text-button"
              onClick={() => {
                if (core.mode === "ready") {
                  void markAllLiveNoticesRead();
                }
              }}
            >
              {uiText("Mark all read ")}
              <CheckCheck size={14} />
            </button>
          </div>
          <div className="notice-list">
            {liveNotices.length === 0 ? (
              <p className="subtle">{uiText("No notifications yet.")}</p>
            ) : (
              liveNotices.map((n) => (
                <article
                  key={n.id}
                  className={n.read ? "read" : ""}
                  onClick={() => {
                    if (!n.read) void markLiveNoticeRead(n.id);
                  }}
                >
                  <span className="dot" />
                  <div>
                    <strong>{n.title}</strong>
                    {n.body && <p>{n.body}</p>}
                  </div>
                </article>
              ))
            )}
          </div>
        </Dialog>
      )}
      {profileOpen && (
        <Dialog
          title={uiText("New agent")}
          onClose={() => setProfileOpen(false)}
        >
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              if (
                !profileName.trim() ||
                (connected && (!creationReady || (newAccount && !modelReady)))
              )
                return;
              if (connected) {
                if (
                  await agents.createProfile({
                    name: profileName,
                    persona: instructions,
                    provider: newAccount ? creationProvider : "none",
                    connectionRef: newAccount,
                    model: newAccount ? newModel : "",
                  })
                ) {
                  setProfileName("");
                  setNewAccount("");
                  setNewModel("");
                  setInstructions("");
                  setProfileOpen(false);
                  closeSettingsModal();
                  navigate("chat");
                }
                return;
              }
            }}
          >
            <div className="settings-body">
              <label htmlFor="new-profile-name">{uiText("Name")}</label>
              <input
                id="new-profile-name"
                autoFocus
                required
                maxLength={48}
                value={profileName}
                onChange={(e) => setProfileName(e.target.value)}
                placeholder={uiText("e.g. Portfolio Researcher")}
              />
              {connected && (
                <>
                  <label>
                    {uiText("Account")}
                    <select
                      aria-label={uiText("Account")}
                      value={newAccount}
                      disabled={agents.busy}
                      onFocus={() => void refreshConnections()}
                      onChange={(e) => {
                        const ref = e.target.value;
                        const chosen = accounts.find(
                          (item) => item.ref === ref,
                        );
                        setNewAccount(ref);
                        setNewModel(
                          chosen?.catalog?.models.find(
                            (item) => item.selectable && item.recommended,
                          )?.id ||
                            chosen?.catalog?.models.find(
                              (item) => item.selectable,
                            )?.id ||
                            "",
                        );
                      }}
                    >
                      <option value="">{uiText("No AI")}</option>
                      {accounts.map((item) => (
                        <option
                          key={item.ref}
                          value={item.ref}
                          disabled={item.locked}
                        >
                          {item.name ||
                            connections?.catalog?.providers.find(
                              (provider) => provider.id === item.provider,
                            )?.name ||
                            item.provider}{" "}
                          ·{" "}
                          {uiText(
                            item.authMethod === "oauth"
                              ? "Google"
                              : item.authMethod === "sign-in"
                                ? "ChatGPT"
                                : item.authMethod === "cli"
                                  ? item.binary === "antigravity"
                                    ? "ACP"
                                    : "CLI"
                                  : item.authMethod === "local"
                                    ? "Server"
                                    : "API key",
                          )}
                        </option>
                      ))}
                      {newAccount && !account && (
                        <option value={newAccount} disabled>
                          {uiText("Unavailable")}
                        </option>
                      )}
                    </select>
                  </label>
                  {newAccount && (
                    <AIModelPicker
                      value={newModel}
                      onChange={setNewModel}
                      connectionRef={newAccount}
                      allowDemo={false}
                      disabled={agents.busy}
                    />
                  )}
                  <button
                    type="button"
                    className="text-button"
                    disabled={agents.busy}
                    onClick={() => {
                      setResumeAgent(true);
                      setResumeAgentsTab(settingsModalTab === "agents");
                      setProfileOpen(false);
                      setProvidersOpen(true);
                    }}
                  >
                    {uiText("Connect provider")}
                  </button>
                  <details>
                    <summary>{uiText("Instructions")}</summary>
                    <textarea
                      aria-label={uiText("Instructions")}
                      maxLength={4000}
                      value={instructions}
                      disabled={agents.busy}
                      onChange={(e) => setInstructions(e.target.value)}
                    />
                  </details>
                </>
              )}
              <p className="subtle">
                {agents.error && <span role="alert">{agents.error}</span>}
              </p>
            </div>
            <div className="dialog-footer">
              <button
                className="secondary"
                type="button"
                onClick={() => setProfileOpen(false)}
              >
                {uiText("Cancel")}
              </button>
              <button
                className="primary"
                disabled={
                  !profileName.trim() ||
                  state.profiles.length >= 30 ||
                  agents.busy ||
                  (connected &&
                    (!creationReady ||
                      agents.profiles.length === 0 ||
                      (!!newAccount && !modelReady)))
                }
              >
                {uiText("Create agent")}
                <Plus size={14} />
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </>
  );
}
