import { useState } from "react";
import { Dialog } from "./shared";
import { Settings2 } from "../icons";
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
  children,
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
  children?: React.ReactNode;
}) {
  const { t } = useUI();
  const [custom, setCustom] = useState(false);
  const google = status.binary === "antigravity";
  const ready = status.installed && status.authenticated;
  const manual = !!(path.trim() || config.trim());
  const codex = status.binary === "codex";
  return (
    <>
      {status.problem && <p role="alert">{status.problem}</p>}
      {google && !ready && (
        <a
          href="https://antigravity.google/docs/install/?tab=cli"
          target="_blank"
          rel="noopener noreferrer"
        >
          {t(
            status.installed
              ? "Sign in to Antigravity, then check again."
              : "Install Antigravity and sign in with Google, then check again.",
          )}
        </a>
      )}
      {google && ready && !existing && <span>{t("Connected")}</span>}
      {!existing && (codex || google) && (
        <button
          type="button"
          className="f-icon-btn"
          title={t("Advanced manual setup")}
          aria-label={t("Advanced manual setup")}
          onClick={() => setCustom(true)}
        >
          <Settings2 size={15} />
        </button>
      )}
      {custom && (
        <Dialog
          className="wt-modal-compact"
          title={t("Advanced manual setup")}
          onClose={() => setCustom(false)}
        >
          <div className="dialog-body">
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
            {children}
            <button
              type="button"
              className="primary"
              disabled={busy}
              onClick={() => {
                setCustom(false);
                onProbe();
              }}
            >
              {t("Check again")}
            </button>
          </div>
        </Dialog>
      )}
      <div className="agent-actions">
        {codex && !manual && status.canAutoInstall && (
          <button
            type="button"
            className="primary"
            data-testid="cli-install-btn"
            disabled={busy}
            onClick={onInstall}
            title={t(remote ? "Remote server" : "This computer")}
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
              className={status.authenticated ? "secondary" : "primary"}
              disabled={busy}
              aria-label={t(
                status.authenticated
                  ? "Sign in with another ChatGPT account"
                  : "Sign in with device code",
              )}
              onClick={onLogin}
            >
              {t(status.authenticated ? "Switch" : "Sign in")}
            </button>
          )}
        <button
          type="button"
          className="secondary"
          disabled={busy}
          aria-label={
            manual ? t("Use existing installation") : t("Check again")
          }
          onClick={onProbe}
        >
          {manual ? t("Use existing installation") : t("Refresh")}
        </button>
      </div>
    </>
  );
}

export function ConnectionMethods({
  provider,
  cli,
  oauth,
  method,
  disabled,
  choose,
}: {
  provider: string;
  cli?: HostCLIStatus | null;
  oauth: boolean;
  method: string;
  disabled: boolean;
  choose: (method: "cli" | "sign-in" | "api-key") => void;
}) {
  const { t } = useUI();
  const google = provider === "google";
  const device =
    cli &&
    (cli.authenticated ||
      (cli.supportsDevice && (cli.installed || cli.canAutoInstall)));
  const runtime =
    cli &&
    (provider !== "openai" ||
      !oauth ||
      method === "cli" ||
      (method !== "sign-in" && device));
  if (!runtime && !oauth) return null;
  return (
    <div
      className="segmented-control"
      role="group"
      aria-label={t("Connection")}
    >
      {runtime && (
        <button
          type="button"
          disabled={disabled}
          aria-label={google ? t("Google account") : undefined}
          aria-pressed={method === "cli"}
          onClick={() => choose("cli")}
        >
          {t(google || provider === "openai" ? "Sign in" : "Connected app")}
        </button>
      )}
      {oauth && (!runtime || google) && (
        <button
          type="button"
          disabled={disabled}
          aria-label={google ? t("Google Cloud project") : undefined}
          aria-pressed={method === "sign-in"}
          onClick={() => choose("sign-in")}
        >
          {t(google ? "Project" : "Sign in")}
        </button>
      )}
      <button
        type="button"
        disabled={disabled}
        aria-pressed={method === "api-key"}
        onClick={() => choose("api-key")}
      >
        {t("API key")}
      </button>
    </div>
  );
}
