import { ClipboardPaste, ExternalLink, Copy } from "../../icons";
import { Dialog } from "../../components/shared";
import type { ProviderSetup } from "./useProviderSetup";
export function ProviderAuthDialogs({
  providerSetup,
}: {
  providerSetup: ProviderSetup;
}) {
  const { signIn, cliAuth } = providerSetup;
  return (
    <>
      {" "}
      {signIn && (
        <Dialog
          title={providerSetup.uiText(providerSetup.providerName)}
          onClose={() => void providerSetup.change("sign-in-cancel")}
        >
          <form
            className="dialog-body signin-modal"
            onSubmit={(e) => {
              e.preventDefault();
              void providerSetup.change("sign-in-complete");
            }}
            autoComplete="off"
          >
            <p role="status">
              {providerSetup.uiText(
                signIn.state === "callback-ready"
                  ? "Ready"
                  : "Waiting for sign-in",
              )}
            </p>
            {providerSetup.error && (
              <p role="alert">{providerSetup.uiText(providerSetup.error)}</p>
            )}
            {signIn.remote ? (
              <>
                <ol className="signin-steps">
                  <li className="signin-step">
                    <span className="signin-step-num" aria-hidden="true">
                      1
                    </span>
                    <a
                      className={
                        providerSetup.signInReady ? "secondary" : "primary"
                      }
                      href={signIn.url}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      <ExternalLink size={14} />
                      <span>{providerSetup.uiText("Open sign-in")}</span>
                    </a>
                  </li>
                  <li className="signin-step">
                    <span className="signin-step-num" aria-hidden="true">
                      2
                    </span>
                    <p className="signin-callout">
                      {providerSetup.uiText(
                        signIn.provider === "openrouter"
                          ? "Copy the code from the finished tab"
                          : "After sign-in, the new tab may be blank or show a connection error. Copy the full 127.0.0.1 address from that tab and paste it below. Keep it private.",
                      )}
                    </p>
                  </li>
                  <li className="signin-step">
                    <span className="signin-step-num" aria-hidden="true">
                      3
                    </span>
                    <label>
                      {providerSetup.uiText(
                        signIn.provider === "openrouter"
                          ? "Code"
                          : "Redirect URL",
                      )}
                      <div className="signin-paste-row">
                        <input
                          aria-label={providerSetup.uiText(
                            signIn.provider === "openrouter"
                              ? "Code"
                              : "Redirect URL",
                          )}
                          placeholder={
                            signIn.provider === "openrouter"
                              ? undefined
                              : "http://127.0.0.1:.../auth/callback?..."
                          }
                          type="password"
                          value={providerSetup.callback}
                          maxLength={4096}
                          autoComplete="off"
                          spellCheck={false}
                          onChange={(e) =>
                            providerSetup.setCallback(e.target.value)
                          }
                        />
                        <button
                          type="button"
                          className="icon-button"
                          aria-label={providerSetup.uiText("Paste")}
                          title={providerSetup.uiText("Paste")}
                          disabled={providerSetup.busy}
                          onClick={() => void providerSetup.pasteCallback()}
                        >
                          <ClipboardPaste size={15} />
                        </button>
                      </div>
                    </label>
                  </li>
                </ol>
                <div className="cli-hint-row">
                  <code>{`fased-app ai-connection --remote --sign-in ${signIn.provider}`}</code>
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={
                      providerSetup.copiedText ===
                      `fased-app ai-connection --remote --sign-in ${signIn.provider}`
                        ? providerSetup.uiText("Copied")
                        : providerSetup.uiText("Copy")
                    }
                    title={
                      providerSetup.copiedText ===
                      `fased-app ai-connection --remote --sign-in ${signIn.provider}`
                        ? providerSetup.uiText("Copied")
                        : providerSetup.uiText("Copy")
                    }
                    onClick={() =>
                      void providerSetup.copyText(
                        `fased-app ai-connection --remote --sign-in ${signIn.provider}`,
                      )
                    }
                  >
                    <Copy size={14} />
                  </button>
                </div>
              </>
            ) : (
              <a
                className={providerSetup.signInReady ? "secondary" : "primary"}
                href={signIn.url}
                target="_blank"
                rel="noopener noreferrer"
              >
                <ExternalLink size={14} />
                <span>{providerSetup.uiText("Open sign-in")}</span>
              </a>
            )}
            {providerSetup.needsPassphrase && (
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
              {(signIn.remote ||
                providerSetup.needsPassphrase ||
                providerSetup.busy) && (
                <button
                  className="primary"
                  disabled={
                    providerSetup.busy ||
                    (providerSetup.needsPassphrase &&
                      providerSetup.passphrase.length < 12) ||
                    !providerSetup.signInReady
                  }
                >
                  {providerSetup.uiText("Finish")}
                </button>
              )}
              <button
                type="button"
                className="secondary"
                disabled={providerSetup.busy}
                onClick={() => void providerSetup.change("sign-in-cancel")}
              >
                {providerSetup.uiText("Cancel")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
      {cliAuth && !signIn && (
        <Dialog
          title={
            cliAuth.binary === "codex"
              ? providerSetup.uiText(
                  cliAuth.ref ? "Reconnect ChatGPT" : "Sign in to ChatGPT",
                )
              : providerSetup.cliAuthLabel
          }
          onClose={() => void providerSetup.change("cli-auth-cancel")}
        >
          <form
            className="dialog-body signin-modal"
            onSubmit={(e) => {
              e.preventDefault();
              void providerSetup.change("cli-connect");
            }}
            autoComplete="off"
          >
            <p role="status">
              {providerSetup.uiText(
                cliAuth.state === "failed"
                  ? "Unavailable"
                  : cliAuth.state === "authenticated"
                    ? "Approved"
                    : "Waiting for sign-in",
              )}
            </p>
            {providerSetup.error && (
              <p role="alert">{providerSetup.uiText(providerSetup.error)}</p>
            )}
            {cliAuth.state === "failed" && cliAuth.message && (
              <p role="alert">{cliAuth.message}</p>
            )}
            {cliAuth.binary === "codex" &&
              cliAuth.state === "awaiting-code" && (
                <p className="field-note">
                  {providerSetup.uiText(
                    "Open the link and enter the code only on the provider’s page. Enable device code login in ChatGPT security settings if prompted, then return here.",
                  )}
                </p>
              )}
            {cliAuth.state === "awaiting-code" && cliAuth.expiresAt > 0 && (
              <p>
                {providerSetup.uiText("Device approval deadline")} ·{" "}
                {new Date(cliAuth.expiresAt * 1000).toLocaleTimeString()}
              </p>
            )}
            {cliAuth.verificationUrl && (
              <a
                className="primary"
                href={cliAuth.verificationUrl}
                target="_blank"
                rel="noopener noreferrer"
              >
                <ExternalLink size={14} />
                <span>{providerSetup.uiText("Open sign-in")}</span>
              </a>
            )}
            {cliAuth.userCode && (
              <div
                className="cli-code-box"
                aria-label={providerSetup.uiText("Device code")}
              >
                <code>{cliAuth.userCode}</code>
                <button
                  type="button"
                  className="icon-button"
                  aria-label={
                    providerSetup.copiedText === cliAuth.userCode
                      ? providerSetup.uiText("Copied")
                      : providerSetup.uiText("Copy")
                  }
                  title={
                    providerSetup.copiedText === cliAuth.userCode
                      ? providerSetup.uiText("Copied")
                      : providerSetup.uiText("Copy")
                  }
                  onClick={() =>
                    void providerSetup.copyText(cliAuth.userCode || "")
                  }
                >
                  <Copy size={15} />
                </button>
              </div>
            )}
            {cliAuth.state === "authenticated" &&
              providerSetup.needsPassphrase && (
                <label>
                  {providerSetup.uiText("Vault passphrase")}
                  <input
                    type="password"
                    autoComplete="off"
                    value={providerSetup.passphrase}
                    maxLength={1024}
                    onChange={(e) =>
                      providerSetup.setPassphrase(e.target.value)
                    }
                  />
                </label>
              )}
            <div className="agent-actions">
              {cliAuth.state === "authenticated" && (
                <button
                  type="submit"
                  className="primary"
                  disabled={
                    providerSetup.busy ||
                    (providerSetup.needsPassphrase &&
                      providerSetup.passphrase.length < 12)
                  }
                >
                  {providerSetup.uiText(cliAuth.ref ? "Reconnect" : "Connect")}
                </button>
              )}
              <button
                type="button"
                className="secondary"
                disabled={providerSetup.busy}
                onClick={() => void providerSetup.change("cli-auth-cancel")}
              >
                {providerSetup.uiText("Cancel")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </>
  );
}
