import { ConnectionMethods } from "../components/CLISetup";
import { useState } from "react";
import { Settings2 } from "../icons";
import { AccessReview } from "./ai-connection/AccessReview";

import { useWorkspace } from "../workspace";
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
  const { openSettingsModal } = useWorkspace();
  const providerSetup = useProviderSetup(startNew);
  const { root, view, signIn, cliAuth } = providerSetup;
  const [details, setDetails] = useState("");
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
          <div className="panel-heading provider-toolbar">
            <h3>
              {providerSetup.uiText(
                providerSetup.provider === "openai" || view?.binary === "codex"
                  ? "ChatGPT"
                  : providerSetup.provider === "google" ||
                      view?.binary === "antigravity"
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
            {view?.ref && (
              <div className="provider-action-bar">
                <button
                  type="button"
                  className="wt-icon-btn"
                  aria-label={providerSetup.uiText("Permissions")}
                  title={providerSetup.uiText("Permissions")}
                  onClick={() =>
                    openSettingsModal("permissions", {
                      connectionRef: view.ref || "",
                      model: view.model || "",
                      purpose: "chat",
                    })
                  }
                >
                  <Shield size={15} />
                </button>
                {view.capabilities &&
                  providerSetup.catalogProvider?.capabilities && (
                    <button
                      type="button"
                      className="wt-icon-btn"
                      title={providerSetup.uiText("Connection details")}
                      aria-label={providerSetup.uiText("Connection details")}
                      onClick={() => setDetails(view.ref || "")}
                    >
                      <Settings2 size={15} />
                    </button>
                  )}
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
                  className="wt-icon-btn"
                  title={providerSetup.uiText("Edit")}
                  aria-label={providerSetup.uiText("Edit")}
                  aria-expanded={providerSetup.editOpen}
                  disabled={providerSetup.busy || !!signIn}
                  onClick={() => providerSetup.setEditOpen(true)}
                >
                  <Pencil size={14} />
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
            {!view?.ref && !providerSetup.isLocal && (
              <ConnectionMethods
                provider={providerSetup.provider}
                cli={providerSetup.cliStatus}
                oauth={
                  !!providerSetup.hasSignIn && providerSetup.signInAvailable
                }
                method={providerSetup.newMethod}
                disabled={providerSetup.busy || !!signIn || !!cliAuth}
                choose={(method) => {
                  providerSetup.methodChosen.current = true;
                  providerSetup.setNewMethod(method);
                  providerSetup.setKey("");
                  providerSetup.setPassphrase("");
                  providerSetup.setCallback("");
                }}
              />
            )}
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
            {view?.planFailure && !providerSetup.editOpen && !signIn && (
              <p role="alert">
                {providerSetup.pausedFailure?.details || view.planFailure}
              </p>
            )}
            {!view?.ref && !signIn && credentialForm.renderCredentialForm()}
          </div>
          {view?.ref && providerSetup.review && (
            <AccessReview
              key={`review:${view.ref}`}
              view={view}
              review={providerSetup.review}
              busy={providerSetup.busy}
              onClose={() => providerSetup.setReview(null)}
              onConfirm={() => {
                const { review } = providerSetup;
                providerSetup.setReview(null);
                if (review === "disable")
                  void providerSetup.toggleAccountEnabled(view.ref, true);
                else if (review) void providerSetup.change(review);
              }}
            />
          )}
          {view?.ref &&
            !providerSetup.review &&
            providerSetup.editOpen &&
            !signIn && (
              <Dialog
                className="wt-modal-compact"
                title={
                  providerSetup.uiText("Edit") +
                  " · " +
                  (view.binary === "codex"
                    ? "ChatGPT"
                    : providerSetup.providerName)
                }
                onClose={() => providerSetup.setEditOpen(false)}
              >
                <div className="dialog-body">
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
              key={`models:${view.ref}`}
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
            providerSetup.catalogProvider?.capabilities &&
            details === view.ref && (
              <Dialog
                className="wt-modal-compact"
                title={providerSetup.uiText("Connection details")}
                onClose={() => setDetails("")}
              >
                <div className="dialog-body">
                  <dl className="settings-detail-kv">
                    {[
                      ["Provider", view.capabilities.destination],
                      [
                        "Chat",
                        view.capabilities.chat ? "Available" : "Unavailable",
                      ],
                      [
                        "Tasks",
                        view.capabilities.taskCandidate
                          ? "Available"
                          : "Unavailable",
                      ],
                      [
                        "Research",
                        view.capabilities.researchCandidate
                          ? "Available"
                          : "Unavailable",
                      ],
                      ["Pricing", view.capabilities.pricing],
                      ["Usage", view.capabilities.usage],
                      [
                        "Last checked",
                        view.catalog?.fetchedAt
                          ? new Date(
                              view.catalog.fetchedAt * 1000,
                            ).toLocaleTimeString()
                          : "",
                      ],
                    ].map(
                      ([key, value]) =>
                        value && (
                          <div key={key}>
                            <dt>{providerSetup.uiText(key)}</dt>
                            <dd
                              title={providerSetup.uiText(
                                (key === "Tasks"
                                  ? view.capabilities?.taskReason
                                  : key === "Chat"
                                    ? view.capabilities?.reason
                                    : "") || value,
                              )}
                            >
                              {providerSetup.uiText(value)}
                            </dd>
                          </div>
                        ),
                    )}
                  </dl>
                </div>
              </Dialog>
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
