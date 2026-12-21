import { ProviderList } from "./ai-connection/ProviderList";
import { ProviderAuthDialogs } from "./ai-connection/ProviderAuthDialogs";
import { useProviderSetup } from "./ai-connection/useProviderSetup";
import { useCredentialForm } from "./ai-connection/useCredentialForm";
import "./Providers.css";

import { RefreshCw, Plus, ArrowLeft, Pencil, Shield } from "../icons";
import { Dialog, ToggleSwitch } from "../components/shared";
import { AddProviderWizard } from "../components/AddProviderWizard";
import {
  defaultLocalEndpoint,
  useAIConnection,
  type Connection,
} from "../ai-connection";
import { ConnectionPicker, AIModelPicker } from "./AIConnectionPickers";
import { ProviderModelsPanel } from "./ProviderModelsPanel";
import { ServiceQuotasSection } from "../components/ServiceQuotasSection";
export { useAIConnection, type Connection, ConnectionPicker, AIModelPicker };

export function AIConnectionSettings({
  startNew = false,
  embedded = false,
}: { startNew?: boolean; embedded?: boolean } = {}) {
  const providerSetup = useProviderSetup(startNew);
  const { root, view, signIn, cliAuth } = providerSetup;
  const credentialForm = useCredentialForm(providerSetup);
  return (
    <section
      className={`providers-page ${embedded ? "is-embedded" : ""}`}
      aria-label={providerSetup.uiText("Providers")}
    >
      {!embedded && (
        <header className="providers-heading">
          <button
            type="button"
            className="shell-icon"
            aria-label={providerSetup.uiText("Back")}
            data-tooltip={providerSetup.uiText("Back")}
            onClick={() => providerSetup.setProvidersOpen(false)}
          >
            <ArrowLeft size={18} />
          </button>
          <h1 ref={providerSetup.pageHeading} tabIndex={-1}>
            {providerSetup.uiText("Providers")}
          </h1>
        </header>
      )}
      <div className="providers-layout">
        <ProviderList providerSetup={providerSetup} embedded={embedded} />{" "}
        <section
          className={`panel ai-connection provider-editor ${embedded ? "settings-providers-detail" : ""}`}
          aria-label={providerSetup.uiText("Connection")}
        >
          <div className="panel-heading">
            <h3>{providerSetup.uiText(providerSetup.providerName)}</h3>
            {view?.authMethod === "oauth" && view.googleProject && (
              <span className="provider-route">{view.googleProject}</span>
            )}
            {providerSetup.catalogProvider?.route && (
              <span className="provider-route">
                {providerSetup.uiText(providerSetup.catalogProvider.route)}
              </span>
            )}
            {view?.ref && view.authMethod === "cli" && (
              <span
                className="provider-model-pill"
                data-testid="cli-mcp-badge"
                title={providerSetup.uiText("Local data & Tasks")}
              >
                {providerSetup.uiText("MCP Tools")}
              </span>
            )}
            <div className="provider-heading-actions">
              {view?.ref && (
                <button
                  className="shell-icon"
                  type="button"
                  aria-label={providerSetup.uiText(
                    embedded ? "Add account" : "Add provider",
                  )}
                  title={providerSetup.uiText(
                    embedded ? "Add account" : "Add provider",
                  )}
                  disabled={providerSetup.busy || !!signIn}
                  onClick={() => {
                    providerSetup.methodChosen.current = false;
                    providerSetup.setSelected("new");
                    providerSetup.setNewProvider(providerSetup.provider);
                    providerSetup.setCliName("");
                    providerSetup.setCliBinary("");
                    providerSetup.setCliBinaryPath("");
                    providerSetup.setCliConfigDir("");
                    providerSetup.setNewMethod(
                      providerSetup.provider === "local"
                        ? "local"
                        : providerSetup.provider === "openai" &&
                            root?.signInAvailable
                          ? "sign-in"
                          : "api-key",
                    );
                    providerSetup.setCallback("");
                    providerSetup.setKey("");
                    providerSetup.setServerPreset(defaultLocalEndpoint);
                    providerSetup.setEndpoint(defaultLocalEndpoint);
                    providerSetup.setPassphrase("");
                  }}
                >
                  <Plus size={16} />
                </button>
              )}
              <button
                type="button"
                className="shell-icon"
                aria-label={providerSetup.uiText("Refresh models")}
                title={providerSetup.uiText("Refresh models")}
                disabled={providerSetup.busy || !view?.ref || view.locked}
                onClick={() => void providerSetup.change("models-refresh")}
              >
                <RefreshCw
                  size={16}
                  className={providerSetup.busy ? "spin" : ""}
                />
              </button>
            </div>
          </div>
          <div className="agent-record-body">
            {!view?.ref && providerSetup.regionalProviders.length > 1 && (
              <div
                className="segmented-control"
                role="group"
                aria-label={providerSetup.uiText("Region")}
              >
                {providerSetup.regionalProviders.map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    aria-pressed={providerSetup.provider === p.id}
                    disabled={providerSetup.busy || !!signIn}
                    onClick={() => providerSetup.chooseProvider(p.id)}
                  >
                    {providerSetup.uiText(p.route || p.name)}
                  </button>
                ))}
              </div>
            )}
            {!view?.ref &&
              (providerSetup.hasSignIn || !!providerSetup.cliStatus) &&
              (providerSetup.provider !== "google" ||
                providerSetup.signInAvailable ||
                !!providerSetup.cliStatus) && (
                <div
                  className="segmented-control"
                  role="group"
                  aria-label={providerSetup.uiText("Connection")}
                >
                  {providerSetup.hasSignIn &&
                    (providerSetup.provider !== "google" ||
                      providerSetup.signInAvailable) && (
                      <button
                        type="button"
                        aria-pressed={providerSetup.newMethod === "sign-in"}
                        disabled={
                          providerSetup.busy ||
                          !!signIn ||
                          !providerSetup.signInAvailable
                        }
                        onClick={() => {
                          providerSetup.methodChosen.current = true;
                          providerSetup.setNewMethod("sign-in");
                          providerSetup.setKey("");
                          providerSetup.setPassphrase("");
                        }}
                      >
                        {providerSetup.uiText("Sign in")}
                      </button>
                    )}
                  <button
                    type="button"
                    aria-pressed={providerSetup.newMethod === "api-key"}
                    disabled={providerSetup.busy || !!signIn}
                    onClick={() => {
                      providerSetup.methodChosen.current = true;
                      providerSetup.setNewMethod("api-key");
                      providerSetup.setKey("");
                      providerSetup.setPassphrase("");
                      providerSetup.setCallback("");
                    }}
                  >
                    {providerSetup.uiText("API key")}
                  </button>
                  {providerSetup.cliStatus && (
                    <button
                      type="button"
                      aria-pressed={providerSetup.newMethod === "cli"}
                      disabled={providerSetup.busy || !!signIn || !!cliAuth}
                      onClick={() => {
                        providerSetup.methodChosen.current = true;
                        providerSetup.setNewMethod("cli");
                        providerSetup.setKey("");
                        providerSetup.setPassphrase("");
                        providerSetup.setCallback("");
                      }}
                    >
                      {providerSetup.providerClis.some(
                        (c) => c.authenticated,
                      ) && (
                        <span
                          className="cli-status-dot"
                          data-state="ready"
                          aria-hidden="true"
                        />
                      )}
                      {providerSetup.uiText("CLI")}
                    </button>
                  )}
                </div>
              )}
            <p
              className="connection-status"
              role={providerSetup.editOpen || signIn ? undefined : "status"}
            >
              {providerSetup.statusText}
            </p>
            {view?.planPaused && (
              <p role="status">
                {providerSetup.uiText(
                  providerSetup.pausedFailure?.summary ||
                    "Provider unavailable",
                )}
              </p>
            )}
            {providerSetup.error && !providerSetup.editOpen && !signIn && (
              <p role="alert">{providerSetup.uiText(providerSetup.error)}</p>
            )}
            {root &&
              providerSetup.selected &&
              providerSetup.selected !== "new" &&
              !view && (
                <p role="alert">
                  {providerSetup.uiText("Previous connection unavailable")}
                </p>
              )}
            {view?.catalog?.state === "failed" && (
              <p role="alert">{providerSetup.uiText("Models unavailable")}</p>
            )}
            {view?.ref && (
              <div className="provider-action-bar">
                <button
                  type="button"
                  className="provider-action-btn"
                  aria-expanded={providerSetup.editOpen}
                  disabled={providerSetup.busy || !!signIn}
                  onClick={() => providerSetup.setEditOpen(true)}
                >
                  <Pencil size={14} />
                  <span>{providerSetup.uiText("Edit")}</span>
                </button>
                <ToggleSwitch
                  checked={!view.disabled}
                  disabled={providerSetup.busy || !!signIn}
                  label={providerSetup.uiText("Enabled")}
                  onChange={(checked) =>
                    void providerSetup.toggleAccountEnabled(view.ref, !checked)
                  }
                />
              </div>
            )}
            {view?.ref &&
              (view.binaryPath ||
                view.configDir ||
                view.shadowHome ||
                view.launchArgs) && (
                <dl className="settings-detail-kv">
                  {view.binaryPath && (
                    <div>
                      <dt>{providerSetup.uiText("Binary path")}</dt>
                      <dd>{view.binaryPath}</dd>
                    </div>
                  )}
                  {view.configDir && (
                    <div>
                      <dt>{providerSetup.uiText("Config directory")}</dt>
                      <dd>{view.configDir}</dd>
                    </div>
                  )}
                  {view.shadowHome && (
                    <div>
                      <dt>{providerSetup.uiText("Shadow home path")}</dt>
                      <dd>{view.shadowHome}</dd>
                    </div>
                  )}
                  {view.launchArgs && (
                    <div>
                      <dt>{providerSetup.uiText("Launch arguments")}</dt>
                      <dd>{view.launchArgs}</dd>
                    </div>
                  )}
                </dl>
              )}
            {view?.planFailure && !providerSetup.editOpen && !signIn && (
              <p role="alert">
                {providerSetup.pausedFailure?.details || view.planFailure}
              </p>
            )}
            {!view?.ref && !signIn && credentialForm.renderCredentialForm()}
          </div>
          {view?.ref && providerSetup.editOpen && !signIn && (
            <Dialog
              title={providerSetup.uiText("Edit")}
              onClose={() => providerSetup.setEditOpen(false)}
            >
              <div className="dialog-body">
                <p className="connection-status" role="status">
                  {providerSetup.statusText}
                </p>
                {providerSetup.error && (
                  <p role="alert">
                    {providerSetup.uiText(providerSetup.error)}
                  </p>
                )}
                {credentialForm.renderCredentialForm()}
                {view.planFailure && (
                  <p role="alert">
                    {providerSetup.pausedFailure?.details || view.planFailure}
                  </p>
                )}
              </div>
            </Dialog>
          )}
          <ProviderAuthDialogs providerSetup={providerSetup} />{" "}
          {view?.ref && (
            <ProviderModelsPanel
              view={view}
              provider={providerSetup.provider}
              busy={providerSetup.busy}
              onRefresh={() => void providerSetup.change("models-refresh")}
            />
          )}
          {providerSetup.core.mode === "ready" &&
            (providerSetup.provider === "openai" ||
              providerSetup.provider === "anthropic" ||
              providerSetup.provider === "google" ||
              providerSetup.provider === "deepseek" ||
              providerSetup.provider === "xai" ||
              providerSetup.provider === "openrouter") && (
              <div
                className="provider-quota-inline"
                data-testid="ai-provider-inline-quota"
              >
                <div className="provider-quota-inline-head">
                  <Shield size={13} aria-hidden="true" />
                  <strong>{providerSetup.uiText("Spend & Limits")}</strong>
                </div>
                <ServiceQuotasSection
                  core={providerSetup.core}
                  category="ai_provider"
                  serviceIds={[providerSetup.provider]}
                  compact
                  t={providerSetup.uiText}
                />
              </div>
            )}
        </section>
      </div>
      {providerSetup.wizardOpen && (
        <AddProviderWizard
          initialProvider={providerSetup.provider}
          onAdded={(ref) => {
            if (ref) {
              providerSetup.selectionChosen.current = true;
              providerSetup.setSelected(ref);
            }
          }}
          onClose={() => providerSetup.setWizardOpen(false)}
        />
      )}
    </section>
  );
}
