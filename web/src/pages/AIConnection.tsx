import { AccessReview } from "./ai-connection/AccessReview";
import { connectionMethod } from "../provider-signin-ui";
import { AIPrivacy } from "./AIPrivacy";
import { RolePreferences } from "./AIRoles";
import { ProviderList } from "./ai-connection/ProviderList";
import { ProviderAuthDialogs } from "./ai-connection/ProviderAuthDialogs";
import { useProviderSetup } from "./ai-connection/useProviderSetup";
import { useCredentialForm } from "./ai-connection/useCredentialForm";
import "./Providers.css";

import { Plus, ArrowLeft, Pencil, Shield } from "../icons";
import { Dialog, ToggleSwitch } from "../components/shared";
import { AddProviderWizard } from "../components/AddProviderWizard";
import { useAIConnection, type Connection } from "../ai-connection";

import { ProviderModelsPanel } from "./ProviderModelsPanel";
import { ServiceQuotasSection } from "../components/ServiceQuotasSection";
export { useAIConnection, type Connection };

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
        <ProviderList
          providerSetup={providerSetup}
          embedded={embedded}
          defaults={<RolePreferences key={providerSetup.core.instanceId} />}
        />{" "}
        <section
          className={`panel ai-connection provider-editor ${embedded ? "settings-providers-detail" : ""}`}
          aria-label={providerSetup.uiText("Connection")}
        >
          <div className="panel-heading">
            <h3>
              {providerSetup.uiText(
                view?.binary === "codex"
                  ? "ChatGPT"
                  : view?.binary === "antigravity"
                    ? "Google AI"
                    : providerSetup.providerName,
              )}
            </h3>
            {view?.authMethod === "oauth" && view.googleProject && (
              <span className="provider-route">{view.googleProject}</span>
            )}
            {!view?.ref && providerSetup.catalogProvider?.route && (
              <span className="provider-route">
                {providerSetup.uiText(providerSetup.catalogProvider.route)}
              </span>
            )}
            <div className="provider-heading-actions">
              {view?.ref && (
                <button
                  className="shell-icon"
                  type="button"
                  aria-label={providerSetup.uiText("Add another account")}
                  title={providerSetup.uiText("Add another account")}
                  disabled={providerSetup.busy || !!signIn}
                  onClick={() =>
                    providerSetup.chooseProvider(providerSetup.provider)
                  }
                >
                  <Plus size={16} />
                </button>
              )}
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
                        {providerSetup.uiText(
                          providerSetup.provider === "google"
                            ? "Google Cloud project"
                            : "Sign in",
                        )}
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
                      {providerSetup.uiText(
                        providerSetup.cliStatus.binary === "codex"
                          ? "ChatGPT subscription"
                          : providerSetup.cliStatus.binary === "antigravity"
                            ? "Google account"
                            : "Connected app",
                      )}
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
            {providerSetup.error &&
              !providerSetup.editOpen &&
              !cliAuth &&
              !signIn && (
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
                {view.binary === "codex" &&
                  !view.disabled &&
                  !view.locked &&
                  !view.planPaused && (
                    <button
                      className="provider-action-btn"
                      type="button"
                      disabled={providerSetup.busy}
                      onClick={() =>
                        void providerSetup.change("cli-auth-start")
                      }
                    >
                      {providerSetup.uiText("Reconnect")}
                    </button>
                  )}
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
                    checked
                      ? void providerSetup.toggleAccountEnabled(view.ref, false)
                      : providerSetup.setReview("disable")
                  }
                />
              </div>
            )}
            {view?.planFailure && !providerSetup.editOpen && !signIn && (
              <p role="alert">
                {providerSetup.pausedFailure?.details || view.planFailure}
              </p>
            )}
            {!view?.ref && !signIn && credentialForm.renderCredentialForm()}
          </div>
          {view?.ref && providerSetup.review && (
            <AccessReview key={`review-${view.ref}`} setup={providerSetup} />
          )}
          {view?.ref &&
            !providerSetup.review &&
            providerSetup.editOpen &&
            !signIn && (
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
            <AIPrivacy connectionRef={view.ref} model={view.model || ""} />
          )}
          {view?.ref && (
            <ProviderModelsPanel
              key={view.ref}
              view={view}
              provider={providerSetup.provider}
              busy={providerSetup.busy}
              onUnlock={() =>
                view.osProtected
                  ? void providerSetup.change("unlock")
                  : providerSetup.setEditOpen(true)
              }
              onRefresh={() => void providerSetup.change("models-refresh")}
            />
          )}
          {view?.ref &&
            view.capabilities &&
            providerSetup.catalogProvider?.capabilities && (
              <details className="field-note">
                <summary>{providerSetup.uiText("Advanced")}</summary>
                <p>
                  {providerSetup.uiText(connectionMethod(view))} ·{" "}
                  {view.capabilities.destination}
                </p>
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
                <p>
                  {providerSetup.uiText("Chat")} ·{" "}
                  {providerSetup.uiText(
                    view.capabilities.reason || "Available",
                  )}
                </p>
                <p>
                  {providerSetup.uiText("Tasks")} ·{" "}
                  {providerSetup.uiText(
                    view.capabilities.taskReason ||
                      "Eligible for setup · requires a grant",
                  )}
                </p>
                <p>
                  {providerSetup.uiText("Usage")} ·{" "}
                  {providerSetup.uiText(view.capabilities.usage)} ·{" "}
                  {providerSetup.uiText("Pricing")} ·{" "}
                  {providerSetup.uiText(view.capabilities.pricing)}
                </p>
                {view.catalog?.fetchedAt ? (
                  <p>
                    {providerSetup.uiText("Last checked")} ·{" "}
                    {new Date(view.catalog.fetchedAt * 1000).toLocaleString(
                      undefined,
                      { dateStyle: "medium", timeStyle: "long" },
                    )}
                  </p>
                ) : null}
              </details>
            )}
          {view?.authMethod !== "cli" &&
            providerSetup.core.mode === "ready" &&
            providerSetup.catalogProvider?.capabilities?.spendLimits && (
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
