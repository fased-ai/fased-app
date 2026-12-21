import type { ProviderSetup } from "./useProviderSetup";
import { RefreshCw, Copy, TerminalSquare } from "../../icons";
import { PROVIDER_API_KEY_URLS } from "../../ai-connection";
export function useCredentialForm(providerSetup: ProviderSetup) {
  function renderCredentialForm() {
    return (
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (providerSetup.method === "cli") {
            if (
              providerSetup.cliStatus?.installed &&
              providerSetup.cliStatus.authenticated
            ) {
              void providerSetup.change("cli-connect");
            }
            return;
          }
          void providerSetup.change(
            providerSetup.method === "sign-in" ? "sign-in-complete" : "save",
          );
        }}
        autoComplete="off"
      >
        {providerSetup.isLocal && (
          <label>
            {providerSetup.uiText("Endpoint")}
            <input
              type="url"
              value={providerSetup.endpoint}
              maxLength={256}
              spellCheck={false}
              onChange={(e) => providerSetup.setEndpoint(e.target.value)}
            />
          </label>
        )}
        {providerSetup.method === "cli" && (
          <>
            {providerSetup.providerClis.length > 1 &&
              !providerSetup.view?.ref && (
                <div
                  className="segmented-control"
                  role="group"
                  aria-label={providerSetup.uiText("Runtime")}
                >
                  {providerSetup.providerClis.map((c) => (
                    <button
                      key={c.binary}
                      type="button"
                      aria-pressed={
                        providerSetup.cliStatus?.binary === c.binary
                      }
                      disabled={
                        providerSetup.busy ||
                        !!providerSetup.signIn ||
                        !!providerSetup.cliAuth
                      }
                      onClick={() => providerSetup.setCliBinary(c.binary)}
                    >
                      {c.authenticated && (
                        <span
                          className="cli-status-dot"
                          data-state="ready"
                          aria-hidden="true"
                        />
                      )}
                      {c.label}
                    </button>
                  ))}
                </div>
              )}
            <div className="cli-status-card">
              <div className="cli-status-head">
                <TerminalSquare size={15} />
                <strong>
                  {providerSetup.cliStatus?.label || providerSetup.providerName}
                </strong>
                {providerSetup.cliStatus?.version && (
                  <span className="provider-model-pill cli-version-pill">
                    {`v${providerSetup.cliStatus.version}`}
                  </span>
                )}
                <span
                  className="provider-model-pill"
                  data-state={
                    providerSetup.cliStatus?.authenticated ? "ready" : "stale"
                  }
                >
                  {providerSetup.uiText(
                    providerSetup.cliStatus?.authenticated
                      ? "Connected"
                      : providerSetup.cliStatus?.installed
                        ? "Sign in required"
                        : "Not installed",
                  )}
                </span>
              </div>
              {providerSetup.cliStatus?.account && (
                <p className="cli-status-account">
                  {providerSetup.cliStatus.account}
                </p>
              )}
            </div>
            {providerSetup.cliStatus && !providerSetup.cliStatus.installed && (
              <div className="cli-hint-row">
                <code>{providerSetup.cliStatus.installHint}</code>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={
                    providerSetup.copiedText ===
                    providerSetup.cliStatus.installHint
                      ? providerSetup.uiText("Copied")
                      : providerSetup.uiText("Copy")
                  }
                  title={
                    providerSetup.copiedText ===
                    providerSetup.cliStatus.installHint
                      ? providerSetup.uiText("Copied")
                      : providerSetup.uiText("Copy")
                  }
                  onClick={() =>
                    void providerSetup.copyText(
                      providerSetup.cliStatus.installHint,
                    )
                  }
                >
                  <Copy size={14} />
                </button>
              </div>
            )}
            {providerSetup.cliStatus &&
              providerSetup.cliStatus.installed &&
              !providerSetup.cliStatus.authenticated && (
                <div className="cli-hint-row">
                  <code>{providerSetup.cliStatus.loginCommand}</code>
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={
                      providerSetup.copiedText ===
                      providerSetup.cliStatus.loginCommand
                        ? providerSetup.uiText("Copied")
                        : providerSetup.uiText("Copy")
                    }
                    title={
                      providerSetup.copiedText ===
                      providerSetup.cliStatus.loginCommand
                        ? providerSetup.uiText("Copied")
                        : providerSetup.uiText("Copy")
                    }
                    onClick={() =>
                      void providerSetup.copyText(
                        providerSetup.cliStatus.loginCommand,
                      )
                    }
                  >
                    <Copy size={14} />
                  </button>
                </div>
              )}
            {providerSetup.cliStatus?.installed &&
              providerSetup.cliStatus.authenticated &&
              !providerSetup.view?.ref && (
                <>
                  <label>
                    {providerSetup.uiText("Name")}
                    <input
                      value={providerSetup.cliName}
                      maxLength={80}
                      autoComplete="off"
                      placeholder={providerSetup.cliStatus.label}
                      onChange={(e) => providerSetup.setCliName(e.target.value)}
                    />
                  </label>
                  <label>
                    {providerSetup.uiText("Binary path")}
                    <input
                      value={providerSetup.cliBinaryPath}
                      maxLength={260}
                      autoComplete="off"
                      spellCheck={false}
                      placeholder={
                        providerSetup.cliStatus.binaryPath ||
                        providerSetup.cliStatus.binary
                      }
                      onChange={(e) =>
                        providerSetup.setCliBinaryPath(e.target.value)
                      }
                    />
                  </label>
                  <label>
                    {providerSetup.uiText("Config directory")}
                    <input
                      value={providerSetup.cliConfigDir}
                      maxLength={260}
                      autoComplete="off"
                      spellCheck={false}
                      onChange={(e) =>
                        providerSetup.setCliConfigDir(e.target.value)
                      }
                    />
                  </label>
                </>
              )}
          </>
        )}
        {providerSetup.method !== "sign-in" &&
          providerSetup.method !== "cli" && (
            <label>
              {providerSetup.uiText(
                providerSetup.isLocal ? "API key (optional)" : "API key",
              )}
              <input
                type="password"
                autoComplete="off"
                value={providerSetup.key}
                maxLength={256}
                onChange={(e) => providerSetup.setKey(e.target.value)}
              />
            </label>
          )}
        {providerSetup.provider === "anthropic" &&
          providerSetup.method === "api-key" && (
            <label>
              {providerSetup.uiText("Workspace (optional)")}
              <input
                value={providerSetup.workspace}
                maxLength={71}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => providerSetup.setWorkspace(e.target.value)}
                placeholder="wrkspc_…"
              />
            </label>
          )}
        {providerSetup.provider === "google" &&
          providerSetup.method === "sign-in" &&
          !providerSetup.signIn &&
          !providerSetup.view?.ref && (
            <label>
              {providerSetup.uiText("Project")}
              <input
                aria-label={providerSetup.uiText("Project")}
                title={providerSetup.uiText("Google Cloud project")}
                value={providerSetup.googleProject}
                maxLength={30}
                autoComplete="off"
                onChange={(e) => providerSetup.setGoogleProject(e.target.value)}
                required
              />
            </label>
          )}
        {providerSetup.needsPassphrase &&
          (providerSetup.method !== "cli" ||
            !!providerSetup.cliStatus?.authenticated) && (
            <label>
              {providerSetup.uiText("Vault passphrase")}
              <input
                type="password"
                autoComplete="off"
                value={providerSetup.passphrase}
                maxLength={1024}
                onChange={(e) => providerSetup.setPassphrase(e.target.value)}
              />
            </label>
          )}
        <div className="agent-actions">
          {providerSetup.method === "sign-in" ? (
            <>
              <button
                type="button"
                className="primary"
                disabled={
                  providerSetup.busy ||
                  !providerSetup.view ||
                  !providerSetup.signInAvailable ||
                  (providerSetup.provider === "google" &&
                    !providerSetup.view.ref &&
                    !/^[a-z][a-z0-9-]{4,28}[a-z0-9]$/.test(
                      providerSetup.googleProject,
                    ))
                }
                onClick={() => void providerSetup.change("sign-in-start")}
              >
                {providerSetup.uiText(
                  providerSetup.view?.ref
                    ? "Reconnect"
                    : providerSetup.provider === "google"
                      ? "Continue with Google"
                      : providerSetup.provider === "openrouter"
                        ? "Continue"
                        : "Continue with ChatGPT",
                )}
              </button>
              {providerSetup.view?.ref && !providerSetup.signIn && (
                <>
                  <button
                    type="button"
                    className="secondary"
                    disabled={
                      providerSetup.busy ||
                      (providerSetup.needsPassphrase &&
                        providerSetup.passphrase.length < 12)
                    }
                    onClick={() => void providerSetup.change("sign-in-refresh")}
                  >
                    {providerSetup.uiText("Refresh")}
                  </button>
                  <button
                    type="button"
                    className="secondary"
                    disabled={
                      providerSetup.busy ||
                      (providerSetup.needsPassphrase &&
                        providerSetup.passphrase.length < 12)
                    }
                    onClick={() =>
                      void providerSetup.change("sign-in-disconnect")
                    }
                  >
                    {providerSetup.uiText("Disconnect")}
                  </button>
                </>
              )}
            </>
          ) : providerSetup.method === "cli" ? (
            <>
              {providerSetup.cliStatus && !providerSetup.cliStatus.installed ? (
                <>
                  {providerSetup.cliStatus.canAutoInstall && (
                    <button
                      type="button"
                      className="primary"
                      data-testid="cli-install-btn"
                      disabled={providerSetup.busy}
                      onClick={() => void providerSetup.change("cli-install")}
                    >
                      {providerSetup.uiText(
                        providerSetup.busy ? "Installing..." : "Install CLI",
                      )}
                    </button>
                  )}
                  <button
                    type="button"
                    className="secondary"
                    disabled={providerSetup.busy}
                    onClick={() => void providerSetup.change("cli-probe")}
                  >
                    <RefreshCw
                      size={14}
                      className={providerSetup.busy ? "spin" : ""}
                    />
                    <span>{providerSetup.uiText("Check again")}</span>
                  </button>
                </>
              ) : providerSetup.cliStatus &&
                !providerSetup.cliStatus.authenticated ? (
                <>
                  {(providerSetup.cliStatus.supportsDevice ||
                    providerSetup.provider === "anthropic") && (
                    <button
                      type="button"
                      className="primary"
                      disabled={providerSetup.busy || !!providerSetup.cliAuth}
                      onClick={() =>
                        void providerSetup.change("cli-auth-start")
                      }
                    >
                      {providerSetup.uiText("Sign in via CLI")}
                    </button>
                  )}
                  <button
                    type="button"
                    className="secondary"
                    disabled={providerSetup.busy}
                    onClick={() => void providerSetup.change("cli-probe")}
                  >
                    <RefreshCw
                      size={14}
                      className={providerSetup.busy ? "spin" : ""}
                    />
                    <span>{providerSetup.uiText("Check again")}</span>
                  </button>
                </>
              ) : (
                <>
                  <button
                    className="primary"
                    disabled={
                      providerSetup.busy ||
                      !providerSetup.view ||
                      !providerSetup.cliStatus?.authenticated ||
                      (providerSetup.needsPassphrase &&
                        providerSetup.passphrase.length < 12)
                    }
                  >
                    {providerSetup.uiText(
                      providerSetup.view?.ref ? "Reconnect" : "Connect CLI",
                    )}
                  </button>
                  <button
                    type="button"
                    className="secondary"
                    disabled={providerSetup.busy}
                    onClick={() => void providerSetup.change("cli-probe")}
                  >
                    <RefreshCw
                      size={14}
                      className={providerSetup.busy ? "spin" : ""}
                    />
                    <span>{providerSetup.uiText("Check again")}</span>
                  </button>
                </>
              )}
            </>
          ) : (
            <>
              <button
                className="primary"
                disabled={
                  providerSetup.busy ||
                  !providerSetup.view ||
                  (providerSetup.isLocal
                    ? !providerSetup.endpoint
                    : !providerSetup.key) ||
                  (providerSetup.needsPassphrase &&
                    providerSetup.passphrase.length < 12)
                }
              >
                {providerSetup.view?.ref
                  ? providerSetup.uiText("Replace")
                  : providerSetup.uiText("Save")}
              </button>
              {providerSetup.method === "api-key" &&
                PROVIDER_API_KEY_URLS[providerSetup.provider] && (
                  <a
                    className="secondary"
                    href={PROVIDER_API_KEY_URLS[providerSetup.provider]}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {providerSetup.uiText("Get API key")}
                  </a>
                )}
            </>
          )}
          {(providerSetup.view?.ref ||
            (providerSetup.root &&
              !providerSetup.view &&
              providerSetup.selected &&
              providerSetup.selected !== "new")) && (
            <>
              {(!providerSetup.view?.osProtected ||
                providerSetup.view?.planPaused) && (
                <button
                  type="button"
                  className="secondary"
                  disabled={
                    providerSetup.busy ||
                    !providerSetup.view?.ref ||
                    (providerSetup.needsPassphrase &&
                      providerSetup.passphrase.length < 12)
                  }
                  onClick={() => void providerSetup.change("unlock")}
                >
                  {providerSetup.uiText(
                    providerSetup.view?.planPaused ? "Review access" : "Unlock",
                  )}
                </button>
              )}
              {!providerSetup.view?.osProtected && (
                <button
                  type="button"
                  className="secondary"
                  disabled={providerSetup.busy || !providerSetup.view?.ref}
                  onClick={() => void providerSetup.change("lock")}
                >
                  {providerSetup.uiText("Lock")}
                </button>
              )}
              {providerSetup.method !== "sign-in" && (
                <button
                  type="button"
                  className="secondary"
                  disabled={
                    providerSetup.busy ||
                    !providerSetup.view?.ref ||
                    (providerSetup.needsPassphrase &&
                      providerSetup.passphrase.length < 12)
                  }
                  onClick={() => void providerSetup.change("remove")}
                >
                  {providerSetup.uiText("Remove")}
                </button>
              )}
            </>
          )}
        </div>
      </form>
    );
  }

  return { renderCredentialForm };
}
