import type { FormEvent } from "react";
import { Plug, Plus } from "../icons";
import { AgentRulesMemoryPanel } from "../components/AgentRulesMemoryPanel";
import { AgentUsagePanel } from "../components/AgentUsagePanel";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import {
  useWorkspace,
  useWorkspaceDrafts,
  type AgentSettingsDraft,
} from "../workspace";

import { useAIConnection } from "../ai-connection";
import { ModelPicker } from "./AIConnectionPickers";
import { isProvider, providerName, type Provider } from "../state";

export function AgentProfileSettings({
  embedded = false,
}: {
  embedded?: boolean;
}) {
  const { t: uiText } = useUI();
  const t = uiText;
  const core = useCore();
  const { agents, setProvidersOpen, openProvidersWith, setProfileOpen } =
    useWorkspace();
  const { agentSettingsDrafts, setAgentSettingsDrafts } = useWorkspaceDrafts();
  const { view: connection } = useAIConnection();

  const profile = agents.activeProfile!;
  const profileDraftKey = `${core.instanceId}:${agents.profileId}`;
  const initialValues = {
    name: profile.name,
    persona: profile.persona,
    provider: profile.provider as Provider,
    model: profile.model,
    accountRef: profile.connectionRef || "",
  };
  const profileDraft = agentSettingsDrafts.get(profileDraftKey) ?? {
    values: initialValues,
    revision: 0,
    baseline: JSON.stringify(initialValues),
  };
  const { name, persona, provider, model, accountRef } = profileDraft.values;

  function updateProfileDraft(patch: Partial<AgentSettingsDraft["values"]>) {
    setAgentSettingsDrafts((drafts) => {
      const draft = drafts.get(profileDraftKey) ?? profileDraft;
      const values = { ...draft.values, ...patch };
      const next = new Map(drafts);
      if (JSON.stringify(values) === draft.baseline)
        next.delete(profileDraftKey);
      else next.set(profileDraftKey, { ...draft, values });
      return next;
    });
  }

  function reloadProfile(expected?: AgentSettingsDraft) {
    setAgentSettingsDrafts((drafts) => {
      if (
        !drafts.has(profileDraftKey) ||
        (expected && drafts.get(profileDraftKey) !== expected)
      )
        return drafts;
      const next = new Map(drafts);
      next.delete(profileDraftKey);
      return next;
    });
  }

  function submit(fn: () => Promise<void>) {
    return (e: FormEvent) => {
      e.preventDefault();
      void fn();
    };
  }

  const hasAccount = !!(
    connection?.connections?.some((a) => a.provider === provider) ||
    (connection?.provider === provider && !!connection?.ref)
  );

  return (
    <div
      className={`agent-settings-workspace ${embedded ? "is-embedded" : ""}`}
    >
      <nav className="panel agent-profile-list" aria-label={uiText("Agents")}>
        {embedded && (
          <div className="agent-profile-list-head">
            <strong>{uiText("Agents")}</strong>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={uiText("New agent")}
              title={uiText("New agent")}
              onClick={() => setProfileOpen(true)}
            >
              <Plus size={14} aria-hidden="true" />
            </button>
          </div>
        )}
        {agents.profiles.map((item) => (
          <button
            key={item.id}
            type="button"
            data-profile={item.id}
            aria-pressed={item.id === agents.profileId}
            onClick={() => void agents.select(item.id)}
            disabled={agents.busy}
          >
            <span className="avatar small" aria-hidden="true">
              {item.name.slice(0, 2).toUpperCase()}
            </span>
            <span>{item.name}</span>
          </button>
        ))}
      </nav>
      <div className="agent-settings-stack">
        <section className="panel" aria-label={uiText("Agent settings")}>
          <div className="panel-heading">
            <h2>{uiText("Agent")}</h2>
            <button
              type="button"
              className="secondary"
              onClick={() => setProvidersOpen(true)}
            >
              <Plug size={16} />
              {t("Providers")}
            </button>
          </div>
          <form
            className="agent-record-body"
            onSubmit={submit(async () => {
              if (
                await agents.updateProfile(profile.id, {
                  name,
                  persona,
                  provider,
                  connectionRef: accountRef,
                  model,
                })
              ) {
                reloadProfile(profileDraft);
              }
            })}
          >
            <label>
              {uiText("Name")}
              <input
                disabled={agents.busy}
                required
                maxLength={80}
                value={name}
                onChange={(e) => updateProfileDraft({ name: e.target.value })}
              />
            </label>
            <label>
              {uiText("Instructions")}
              <textarea
                disabled={agents.busy}
                maxLength={4000}
                value={persona}
                onChange={(e) =>
                  updateProfileDraft({ persona: e.target.value })
                }
              />
            </label>
            <fieldset className="profile-defaults">
              <legend>{t("Model")}</legend>
              <ModelPicker
                disabled={agents.busy}
                empty="No AI"
                pin={{
                  connectionRef:
                    accountRef ||
                    (connection?.provider === provider ? connection.ref : "") ||
                    "",
                  model,
                }}
                onPick={(pin, id) => {
                  if (id === "none" || isProvider(id))
                    updateProfileDraft({
                      provider: id,
                      accountRef: pin.connectionRef,
                      model: pin.model,
                    });
                }}
              />
              {provider !== "none" && !hasAccount && (
                <button
                  type="button"
                  className="secondary"
                  onClick={() => openProvidersWith({ provider })}
                >
                  {`${uiText("Connect")} ${providerName(provider) || provider}`}
                </button>
              )}
            </fieldset>
            <div className="row-actions">
              <button className="primary" disabled={agents.busy}>
                {uiText("Save agent")}
              </button>
            </div>
          </form>
        </section>
        <AgentRulesMemoryPanel profileId={agents.profileId} />
        <AgentUsagePanel profileId={agents.profileId} />
      </div>
    </div>
  );
}
