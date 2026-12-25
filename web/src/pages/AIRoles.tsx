import { SlidersHorizontal } from "../icons";
import { accountLabel } from "../provider-signin-ui";

import { researchNode } from "../tasks";
import { AIPrivacy } from "./AIPrivacy";
import { useState } from "react";
import { useAIConnection } from "../ai-connection";
import { roleNames, type Role, type Roles, type Pin } from "../ai-routes";
import { Dialog } from "../components/shared";
import { useUI } from "../ui-preferences";
import { ModelPicker } from "./AIConnectionPickers";

const keys = Object.keys(roleNames) as Role[];

export function RouteFields({
  pin,
  onPick,
  scheduled = false,
  localOnly = false,
  empty,
}: {
  pin: Pin;
  onPick: (p: Pin) => void;
  scheduled?: boolean;
  localOnly?: boolean;
  empty: string;
}) {
  const { view } = useAIConnection();
  const { t } = useUI();
  const account = view?.connections?.find((a) => a.ref === pin.connectionRef);
  const status = account?.capabilities;
  return (
    <>
      <ModelPicker
        pin={pin}
        localOnly={localOnly}
        scheduled={scheduled}
        empty={empty}
        onPick={onPick}
      />
      {!localOnly && (
        <AIPrivacy
          connectionRef={pin.connectionRef}
          model={pin.model}
          scheduled={scheduled}
        />
      )}
      {scheduled && status && !status.taskCandidate && (
        <small>{t("Draft only · scheduling unavailable")}</small>
      )}
    </>
  );
}

export function RolePreferences() {
  const { view, core, refresh } = useAIConnection();
  const { t } = useUI();
  const [draft, setDraft] = useState<Roles>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  async function save() {
    setBusy(true);
    try {
      await core.request("agents/v2/ai-roles", "PUT", draft);
      await refresh();
      setDraft(undefined);
    } catch {
      setError(t("Check each account and model, then save again."));
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <button
        className="f-icon-btn"
        title={t("Model defaults")}
        aria-label={t("Model defaults")}
        type="button"
        onClick={() => {
          setError("");
          setDraft({
            fast: { ask: true },
            chat: { ask: true },
            deep: { ask: true },
            ...view?.roles,
          });
        }}
      >
        <SlidersHorizontal size={15} />
      </button>
      {draft && (
        <Dialog
          className="wt-modal-compact"
          title={t("Model defaults")}
          onClose={() => setDraft(undefined)}
        >
          <div className="dialog-body model-defaults">
            {keys.map((role) => {
              const choice = draft[role];
              return (
                <fieldset key={role} disabled={busy}>
                  <legend>{t(roleNames[role])}</legend>
                  <ModelPicker
                    defaults
                    empty={role === "fast" ? "No default" : "Ask each time"}
                    pin={
                      choice && "model" in choice
                        ? choice
                        : { connectionRef: "", model: "" }
                    }
                    onPick={(pin) =>
                      setDraft({
                        ...draft,
                        [role]: pin.connectionRef ? pin : { ask: true },
                      })
                    }
                  />
                </fieldset>
              );
            })}
            {error && <p role="alert">{error}</p>}
            <button type="button" disabled={busy} onClick={() => void save()}>
              {t("Save defaults")}
            </button>
          </div>
        </Dialog>
      )}
    </>
  );
}

export function ReviewRoutes({
  task,
  close,
  approve,
}: {
  task: import("../tasks").UniversalTask;
  close: () => void;
  approve: () => void;
}) {
  const { view } = useAIConnection();
  const { t } = useUI();
  const nodes =
    task.workflowGraph?.nodes.filter(
      (n) => n.kind === "ai_governor" && n.subtype !== "news_thesis",
    ) ?? [];
  const research = nodes.some(researchNode);
  const legacy = task.workflowGraph?.nodes.some(
    (n) =>
      n.config &&
      ("isolatedRuntime" in n.config ||
        n.config.disclosure === "redacted-news-v1"),
  );
  const expires = task.constraints?.expiresAt ?? 0;
  const limit = task.constraints?.maxRuns ?? 0;
  const valid =
    !research ||
    (task.goalDomain === "research" &&
      task.goalObjective.trim() &&
      task.scheduleKind === "interval" &&
      (task.scheduleSpec?.intervalSec ?? 0) >= 60 &&
      expires > Date.now() / 1000 &&
      expires <= Date.now() / 1000 + 86400 &&
      limit > (task.runCount ?? 0) &&
      limit <= 24 &&
      !task.constraints?.maxSpendUsd);
  const routes = (
    nodes.length ? nodes : [{ id: "task", label: task.name, config: undefined }]
  ).map((n) => {
    const cfg = n.config;
    const override = !task.tainted && cfg?.provider && cfg.provider !== "auto";
    const ref = override ? cfg?.provider : task.attachments.aiProvider;
    const model = override ? cfg?.model : task.attachments.aiModel;
    const a = view?.connections?.find((a) => a.ref === ref);
    const ready =
      a?.capabilities?.taskCandidate &&
      a.catalog?.models.some(
        (m) =>
          m.connectionRef === ref &&
          m.id === model &&
          m.selectable &&
          m.availability === "available",
      );
    return (
      <li key={n.id}>
        {n.label || n.id} ·{" "}
        {(a && accountLabel(a)) || a?.provider || t("Unavailable")} ·{" "}
        {String(model || t("Choose model"))} · {a?.capabilities?.destination} ·{" "}
        {t(a?.capabilities?.pricing || "Unknown pricing")}{" "}
        {!ready && t("Check route before activation")}
      </li>
    );
  });
  return (
    <section className="tsk-permissions" aria-label={t("Review Task AI")}>
      <h2>
        {t("Permissions")} · {task.name}
      </h2>
      <ul>{routes}</ul>
      {legacy && (
        <p role="alert">{t("Retired connection. Create a new Task.")}</p>
      )}
      {research && !legacy && (
        <>
          <p>{task.goalObjective}</p>
          {valid ? (
            <p>
              {t("Starts immediately, then every")}{" "}
              {task.scheduleSpec.intervalSec} s · {limit - (task.runCount ?? 0)}{" "}
              {t("runs left")} · {t("Expires")}{" "}
              {new Date(expires * 1000).toLocaleString()}
            </p>
          ) : (
            <p role="alert">
              {t(
                "Set an objective, interval ≥ 60 s, expiry within 24 h, 1–24 runs and zero spend.",
              )}
            </p>
          )}
          <p>
            {task.workflowGraph?.nodes.some(
              (n) => n.config?.mcpRead === "get_world_intel",
            )
              ? t("MCP · one World Intel read per run, up to five headlines")
              : t("Local snapshot only. No MCP tools.")}{" "}
            · {t("No trades or paid fallback")}
          </p>
          <details className="trd-tech-details">
            <summary>{t("Inputs and limits")}</summary>
            {task.workflowGraph?.nodes.some(
              (n) => n.subtype === "world_intel",
            ) && <p>{t("News · past hour · urgency ≥ 60%")}</p>}
            {task.workflowGraph?.nodes.some(
              (n) => n.subtype === "fasedscript",
            ) && <p>{t("Closed bars and strategy evidence")}</p>}
            <p>
              {t("Source IDs, times, units, prompts and previous findings")}
            </p>
            {nodes.map((n) =>
              n.config?.prompt ? (
                <p key={n.id}>
                  {n.label || n.id} · {String(n.config.prompt)}
                </p>
              ) : null,
            )}
            <p>
              {t(
                "3 calls · 45 s · 16,384 tokens per run · 24 scheduled attempts per UTC day. Pause or stop to revoke.",
              )}
            </p>
          </details>
        </>
      )}
      <div className="tsk-options">
        <button type="button" className="wt-btn-soft" onClick={close}>
          {t("Cancel")}
        </button>
        <button
          type="button"
          className="primary"
          onClick={approve}
          disabled={!valid || legacy}
        >
          {t("Confirm activation")}
        </button>
      </div>
    </section>
  );
}
