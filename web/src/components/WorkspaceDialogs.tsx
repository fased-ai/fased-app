import { AIModelPicker, useAIConnection } from "../pages/AIConnection";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { useUI } from "../ui-preferences";
import { InstanceSummary, RemoteConnection } from "./InstanceConnection";
import {
  ArrowRight,
  Check,
  CheckCheck,
  FlaskConical,
  Globe2,
  LockKeyhole,
  Monitor,
  Plus,
  Server,
  ShieldCheck,
} from "../icons";
import {
  providerNames,
  isProvider,
  walletNames,
  type Provider,
  type WalletMode,
} from "../state";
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
    dispatch,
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
    resetOpen,
    setResetOpen,
    setToast,
    profileName,
    setProfileName,
    navigate,
    notify,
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
      {setupOpen &&
        (connected ? (
          <Dialog
            title={uiText("Instance")}
            onClose={() => setSetupOpen(false)}
          >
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
              {core.error && <p role="alert">{core.error}</p>}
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
        ) : (
          <Dialog
            title={uiText("Make this workspace yours")}
            onClose={() => setSetupOpen(false)}
            wide
          >
            <div
              className="setup-progress"
              aria-label={`Setup step ${state.setup.step + 1} of 4`}
            >
              {["Location", "Wallet", "AI", "Review"].map((label, i) => (
                <span
                  className={i <= state.setup.step ? "active" : ""}
                  key={label}
                >
                  <i>{i < state.setup.step ? <Check size={12} /> : i + 1}</i>
                  {label}
                </span>
              ))}
            </div>
            <div className="setup-body">
              <p className="prototype-caption">
                <FlaskConical size={14} />
                {connected
                  ? uiText("Preferences are saved on this instance.")
                  : uiText(
                      "Setup simulation · no services or accounts are created",
                    )}
              </p>
              {core.error && connected && (
                <p className="core-error" role="alert">
                  {core.error}
                </p>
              )}
              {state.setup.step === 0 &&
                (connected ? (
                  <>
                    <InstanceSummary />
                    <RemoteConnection />
                  </>
                ) : (
                  <>
                    <h3>{uiText("Where will your instance run?")}</h3>
                    <p>
                      {uiText(
                        "Use one instance from a desktop window, browser or CLI.",
                      )}
                    </p>
                    <div className="choice-grid">
                      {(["local", "vps"] as const).map((host) => (
                        <button
                          className={`choice ${state.setup.host === host ? "selected" : ""}`}
                          key={host}
                          aria-pressed={state.setup.host === host}
                          onClick={() =>
                            dispatch({ type: "setup", patch: { host } })
                          }
                        >
                          {host === "local" ? (
                            <Monitor size={25} />
                          ) : (
                            <Server size={25} />
                          )}
                          <strong>
                            {host === "local"
                              ? uiText("Local")
                              : uiText("Remote")}
                          </strong>
                          <span>
                            {host === "local"
                              ? uiText(
                                  "Simpler setup. New decisions require your computer to be awake.",
                                )
                              : uiText(
                                  "Always-on host. Private access and application authentication are required.",
                                )}
                          </span>
                        </button>
                      ))}
                    </div>
                    {state.setup.host === "vps" && (
                      <div className="info-banner">
                        <Globe2 size={17} />
                        <div>
                          <strong>
                            {uiText("Private access, before remote use.")}
                          </strong>
                          <span>
                            {uiText(
                              "The working installer will guide Tailscale authorization or an SSH tunnel. This preview changes no network settings.",
                            )}
                          </span>
                        </div>
                      </div>
                    )}
                  </>
                ))}
              {state.setup.step === 1 && (
                <>
                  <h3>{uiText("Choose your wallet capability")}</h3>
                  <p>
                    {uiText(
                      "You can explore first and connect an account later.",
                    )}
                  </p>
                  <div className="wallet-choices">
                    {(
                      [
                        "skip",
                        "watch",
                        "external",
                        "automation",
                      ] as WalletMode[]
                    ).map((mode) => (
                      <button
                        key={mode}
                        className={`choice compact ${state.setup.walletMode === mode ? "selected" : ""}`}
                        aria-pressed={state.setup.walletMode === mode}
                        onClick={() =>
                          dispatch({
                            type: "setup",
                            patch: { walletMode: mode },
                          })
                        }
                      >
                        <span>
                          <strong>{walletNames[mode]}</strong>
                          <small>
                            {
                              {
                                skip: "No wallet required to explore.",
                                watch:
                                  "Read-only. No key or signing authority.",
                                external:
                                  "Approve supported actions in your own wallet.",
                                automation:
                                  "Dedicated operating key in the isolated signer.",
                              }[mode]
                            }
                          </small>
                        </span>
                        {state.setup.walletMode === mode && <Check size={17} />}
                      </button>
                    ))}
                  </div>
                  {state.setup.walletMode === "automation" && (
                    <div className="info-banner amber">
                      <LockKeyhole size={17} />
                      <div>
                        <strong>
                          {uiText("Manual unlock is the default.")}
                        </strong>
                        <span>
                          {uiText(
                            "Keys, backup and permission setup are not implemented in P1. No key will be generated here.",
                          )}
                        </span>
                      </div>
                    </div>
                  )}
                </>
              )}
              {state.setup.step === 2 && (
                <>
                  <h3>{uiText("Add AI when a task needs it")}</h3>
                  <p>
                    {uiText(
                      "Deterministic tasks can work without an AI account. This step saves a preference only.",
                    )}
                  </p>
                  <div className="wallet-choices">
                    {Object.entries(providerNames).map(([id, name]) => (
                      <button
                        key={id}
                        className={`choice compact ${state.setup.provider === id ? "selected" : ""}`}
                        aria-pressed={state.setup.provider === id}
                        onClick={() =>
                          dispatch({
                            type: "setup",
                            patch: { provider: id as Provider },
                          })
                        }
                      >
                        <span>
                          <strong>
                            {id === "none" ? uiText("Set up later") : name}
                          </strong>
                          <small>
                            {id === "none"
                              ? uiText("Start without a provider.")
                              : uiText(
                                  "Real authentication belongs to a later phase.",
                                )}
                          </small>
                        </span>
                        {state.setup.provider === id && <Check size={17} />}
                      </button>
                    ))}
                  </div>
                  <p className="subtle">
                    {uiText(
                      "No API keys, login tokens or subscription credentials are accepted in this prototype.",
                    )}
                  </p>
                </>
              )}
              {state.setup.step === 3 && (
                <>
                  <h3>{uiText("A clear starting point")}</h3>
                  <p>
                    {uiText(
                      "Review your preferences before returning to the workspace.",
                    )}
                  </p>
                  <dl className="review-list">
                    <div>
                      <dt>{uiText("Location")}</dt>
                      <dd>
                        {state.setup.host === "local"
                          ? uiText("Local")
                          : uiText("Remote")}
                        {uiText(" · simulated")}
                      </dd>
                    </div>
                    <div>
                      <dt>{uiText("Wallet mode")}</dt>
                      <dd>{walletNames[state.setup.walletMode]}</dd>
                    </div>
                    <div>
                      <dt>{uiText("AI preference")}</dt>
                      <dd>{providerNames[state.setup.provider]}</dd>
                    </div>
                    <div>
                      <dt>{uiText("Execution")}</dt>
                      <dd>{uiText("Unavailable · prototype only")}</dd>
                    </div>
                  </dl>
                  <div className="info-banner">
                    <ShieldCheck size={17} />
                    <div>
                      <strong>
                        {uiText("No financial authority is created.")}
                      </strong>
                      <span>
                        {uiText(
                          "Wallet keys, grants, live accounts and provider connections remain unconfigured.",
                        )}
                      </span>
                    </div>
                  </div>
                </>
              )}
            </div>
            <div className="dialog-footer">
              <button
                className="secondary"
                disabled={core.saving}
                onClick={() =>
                  state.setup.step > 0
                    ? dispatch({
                        type: "setup",
                        patch: { step: state.setup.step - 1 },
                      })
                    : setSetupOpen(false)
                }
              >
                {state.setup.step > 0
                  ? uiText("Back")
                  : uiText("Explore first")}
              </button>
              <button
                className="primary"
                disabled={core.saving}
                onClick={async () => {
                  if (state.setup.step < 3)
                    dispatch({
                      type: "setup",
                      patch: { step: state.setup.step + 1 },
                    });
                  else {
                    if (connected) {
                      if (!(await core.updateSetup({ complete: true }))) return;
                    } else
                      dispatch({ type: "setup", patch: { complete: true } });
                    setSetupOpen(false);
                    notify(
                      "Setup preferences saved",
                      connected
                        ? "Preferences saved to this instance. No wallet or AI connection was created."
                        : "Only prototype preferences were saved. No wallet, AI connection or service was created.",
                    );
                  }
                }}
              >
                {state.setup.step < 3
                  ? uiText("Continue")
                  : connected
                    ? uiText("Save setup preferences")
                    : uiText("Save prototype preferences")}
                <ArrowRight size={15} />
              </button>
            </div>
          </Dialog>
        ))}
      {noticesOpen && (
        <Dialog
          title={uiText("Notification inbox")}
          onClose={() => setNoticesOpen(false)}
        >
          <div className="notice-tools">
            {core.mode !== "ready" && (
              <p className="subtle">
                {uiText("Durable prototype events. No external deliveries.")}
              </p>
            )}
            <button
              className="text-button"
              onClick={() => {
                if (core.mode === "ready") {
                  void markAllLiveNoticesRead();
                } else {
                  dispatch({ type: "read-notices" });
                }
              }}
            >
              {uiText("Mark all read ")}
              <CheckCheck size={14} />
            </button>
          </div>
          <div className="notice-list">
            {core.mode === "ready" ? (
              liveNotices.length === 0 ? (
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
              )
            ) : (
              state.notices.map((n) => (
                <article key={n.id} className={n.read ? "read" : ""}>
                  <span className="dot" />
                  <div>
                    <strong>{n.title}</strong>
                    <p>{n.detail}</p>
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
              dispatch({
                type: "add-profile",
                name: profileName,
                role: "Custom research profile",
              });
              setProfileName("");
              setProfileOpen(false);
              navigate("chat");
              notify(
                "Prototype profile created",
                "A local persona was added. No wallet or spending authority was created.",
              );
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
      {resetOpen && (
        <Dialog
          title={uiText("Reset prototype preferences?")}
          onClose={() => setResetOpen(false)}
        >
          <div className="settings-body">
            <p>
              {uiText(
                "This removes this browser's demo setup, custom profiles, notes and inbox events. It affects no wallet, account or external service.",
              )}
              {connected && uiText(" Your setup is preserved.")}
            </p>
          </div>
          <div className="dialog-footer">
            <button className="secondary" onClick={() => setResetOpen(false)}>
              {uiText("Keep preferences")}
            </button>
            <button
              className="primary"
              onClick={() => {
                dispatch({ type: "reset" });
                setResetOpen(false);
                navigate("overview");
                setToast("Prototype preferences reset");
              }}
            >
              {uiText("Reset prototype")}
            </button>
          </div>
        </Dialog>
      )}
    </>
  );
}
