import type { HostCLIStatus } from "../ai-connection";
import { useUI } from "../ui-preferences";

export function cliProbe(
  binary: string | undefined,
  path: string,
  config: string,
) {
  return binary === "codex" && (path.trim() || config.trim())
    ? {
        action: "cli-probe",
        provider: "openai",
        binary,
        binaryPath: path.trim(),
        configDir: config.trim(),
      }
    : { action: "cli-probe" };
}

export function ClaudeSetup() {
  const { t } = useUI();
  return (
    <p>
      {t("Fased Chat uses an Anthropic API key with separate billing.")}{" "}
      <a
        href="https://code.claude.com/docs/en/authentication"
        target="_blank"
        rel="noopener noreferrer"
      >
        {t("Use your subscription separately in Claude Code")}
      </a>
    </p>
  );
}

export function CLISetup({
  status,
  remote,
  busy,
  path,
  setPath,
  config,
  setConfig,
  onProbe,
  onInstall,
  onLogin,
  existing,
}: {
  status: HostCLIStatus;
  remote: boolean;
  busy: boolean;
  path: string;
  setPath: (v: string) => void;
  config: string;
  setConfig: (v: string) => void;
  onProbe: () => void;
  onInstall: () => void;
  onLogin: () => void;
  existing?: boolean;
}) {
  const { t } = useUI();
  if (status.binary === "antigravity") {
    const ready = status.authenticated && status.installed;
    return (
      <div className="cli-status-card">
        <strong>
          {t(remote ? "Google on this server" : "Google on this computer")}
        </strong>
        {ready ? (
          <p>
            {t(
              existing
                ? "Signed in through Antigravity."
                : "Signed in through Antigravity. Connect to use this account in Fased.",
            )}
          </p>
        ) : (
          <p>
            {t(
              status.installed
                ? "Sign in to Antigravity, then check again."
                : "Install Antigravity and sign in with Google, then check again.",
            )}{" "}
            <a
              href="https://antigravity.google/docs/install/?tab=cli"
              target="_blank"
              rel="noopener noreferrer"
            >
              {t("Google setup guide")}
            </a>
          </p>
        )}
        <button type="button" disabled={busy} onClick={onProbe}>
          {t("Check again")}
        </button>
        <details>
          <summary>{t("Advanced")}</summary>
          {status.installed && !ready && <code>{status.loginCommand}</code>}
          <label>
            {t("Binary path")}
            <input
              value={path}
              maxLength={260}
              placeholder={status.binaryPath}
              onChange={(e) => setPath(e.target.value)}
            />
          </label>
          <label>
            {t("Config directory")}
            <input
              value={config}
              maxLength={260}
              onChange={(e) => setConfig(e.target.value)}
            />
          </label>
        </details>
      </div>
    );
  }
  const manual = !!(path.trim() || config.trim());
  const codex = status.binary === "codex";
  return (
    <>
      <div className="field-note" data-testid="cli-readiness">
        <strong>{remote ? t("Remote server") : t("This computer")}</strong>
        {codex && (
          <>
            <p>
              {status.canAutoInstall
                ? t(
                    "Install OpenAI Codex 0.180.0 (Apache-2.0) under ~/.fased/tools for the host user running Fased. Fased verifies the GitHub download before opening device sign-in. No npm or administrator access required.",
                  )
                : status.managed
                  ? t("Fased manages this installation.")
                  : t("Use the existing installation on this host.")}
            </p>
            <p>
              {t(
                "Device approval opens at auth.openai.com. Login stays in the execution account’s Codex home. Chat can send your prompt, selected context and tool results to OpenAI. No sample is sent during setup.",
              )}
            </p>
          </>
        )}
        {!codex && (
          <p>
            {t(
              "Automatic installation and device sign-in are unavailable for this runtime.",
            )}
          </p>
        )}
        {status.problem && <p role="alert">{status.problem}</p>}
      </div>
      {codex && !existing && (
        <details open={status.authenticated || undefined}>
          <summary>{t("Advanced manual setup")}</summary>
          <p className="field-note">
            {t(
              "Install and sign in on the host running Fased. Enter the absolute executable path and a separate Codex home for this account. Never enter a token.",
            )}
          </p>
          <label>
            {t("Binary path")}
            <input
              autoComplete="off"
              disabled={busy}
              value={path}
              maxLength={260}
              spellCheck={false}
              placeholder={status.binaryPath || status.binary}
              onChange={(e) => setPath(e.target.value)}
            />
          </label>
          <label>
            {t("Config directory")}
            <input
              autoComplete="off"
              disabled={busy}
              value={config}
              maxLength={260}
              spellCheck={false}
              onChange={(e) => setConfig(e.target.value)}
            />
          </label>
        </details>
      )}
      <div className="agent-actions">
        {codex && !manual && status.canAutoInstall && (
          <button
            type="button"
            className="primary"
            data-testid="cli-install-btn"
            disabled={busy}
            onClick={onInstall}
          >
            {status.managed
              ? t("Repair and sign in")
              : t("Install and sign in")}
          </button>
        )}
        {codex &&
          !manual &&
          status.installed &&
          !status.problem &&
          !existing &&
          status.supportsDevice && (
            <button
              type="button"
              className="primary"
              disabled={busy}
              onClick={onLogin}
            >
              {status.authenticated
                ? t("Sign in with another ChatGPT account")
                : remote
                  ? t("Sign in with device code")
                  : t("Sign in via CLI")}
            </button>
          )}
        <button
          type="button"
          className="secondary"
          disabled={busy}
          onClick={onProbe}
        >
          {manual ? t("Use existing installation") : t("Check again")}
        </button>
      </div>
    </>
  );
}
