import { SlidersHorizontal } from "../icons";
import { accountLabel } from "../provider-signin-ui";

import {
  taskExpiryLabel,
  formatTaskSchedule,
  researchNode,
  manualExample,
} from "../tasks";
import {
  DataAccessLink,
  type ConversationContext,
} from "../components/DataPermissions";
import { useEffect, useState } from "react";
import { useAIConnection } from "../ai-connection";
import { roleNames, type Role, type Roles, type Pin } from "../ai-routes";
import { Dialog } from "../components/shared";
import { useUI } from "../ui-preferences";
import { ModelPicker, taskReady } from "./AIConnectionPickers";

const keys = Object.keys(roleNames) as Role[];

export function RouteFields({
  pin,
  context,
  onPick,
  scheduled = false,
  research = false,
  example = false,
  empty,
}: {
  pin: Pin;
  context?: ConversationContext;
  onPick: (p: Pin) => void;
  scheduled?: boolean;
  research?: boolean;
  example?: boolean;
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
        research={research}
        scheduled={scheduled}
        empty={empty}
        onPick={onPick}
      />
      {!example &&
        (!research ||
          (status?.researchCandidate && account?.authMethod === "cli")) && (
          <DataAccessLink
            context={context}
            connectionRef={pin.connectionRef}
            model={pin.model}
            scheduled={scheduled}
          />
        )}
      {scheduled && status && !taskReady(account, research) && (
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
                    empty="No default"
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
              {t("Save")}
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
  preapprove,
}: {
  task: import("../tasks").UniversalTask;
  close: () => void;
  approve: () => void;
  preapprove?: () => void;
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
  const [, refreshDeadline] = useState(0);
  useEffect(() => {
    const ms = expires * 1000 - Date.now();
    if (ms <= 0 || ms > 2147483647) return;
    const timer = window.setTimeout(() => refreshDeadline(Date.now()), ms);
    return () => window.clearTimeout(timer);
  }, [expires]);
  const limit = task.constraints?.maxRuns ?? 0;
  const example = manualExample(task.workflowGraph);
  const validResearch =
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
  const binding = task.executionBinding ?? {};
  const remaining = limit - (task.runCount ?? 0);
  const once = task.scheduleKind === "once";
  const capped =
    !!task.constraints?.maxSpendUsd && (once || limit > 0 || expires > 0);
  const valid =
    !!task.policyHash &&
    !example &&
    validResearch &&
    (!limit || remaining > 0) &&
    (!expires || expires > Date.now() / 1000) &&
    (!once || !task.runCount) &&
    (!task.financialReview || capped);
  const steps = task.workflowGraph?.nodes ?? [];
  const inputs = [
    ...new Set(
      steps
        .filter((n) => n.kind === "data")
        .map((n) => (n.subtype || n.label || n.id).replaceAll("_", " ")),
    ),
  ];
  const actions = steps
    .filter((n) => n.kind === "action" || n.kind === "notify")
    .map((n) => (n.subtype || n.label || n.id).replaceAll("_", " "));
  const tools = [
    ...(task.attachments?.skillIds ?? []),
    ...steps.map((n) => n.config?.mcpRead).filter((x) => typeof x === "string"),
  ];
  const ai =
    task.execMode !== "standalone" && (nodes.length > 0 || !steps.length);
  const labels = new Map<string, string>();
  const groups = new Map<string, string[]>();
  for (const step of steps) {
    const label =
      step.label && step.label !== step.kind
        ? step.label
        : step.kind === "data" && step.subtype
          ? step.subtype.replaceAll("_", " ")
          : step.id;
    if (!groups.has(label)) groups.set(label, []);
    groups.get(label)!.push(step.id);
  }
  for (const [label, ids] of groups) {
    ids.forEach((id, i) =>
      labels.set(id, ids.length > 1 ? `${label} ${i + 1}` : label),
    );
  }
  const routeDetails: React.ReactNode[] = [];
  let routesReady = true;
  const routes = (
    !ai
      ? []
      : nodes.length
        ? nodes
        : [{ id: "task", label: task.name, config: undefined }]
  ).map((n) => {
    const parents = task.workflowGraph?.edges
      ?.filter((edge) => edge.target === n.id)
      .map((edge) => labels.get(edge.source) ?? edge.source);
    const cfg = n.config;
    const override = !task.tainted && cfg?.provider && cfg.provider !== "auto";
    const ref = override ? cfg?.provider : task.attachments.aiProvider;
    const model = override ? cfg?.model : task.attachments.aiModel;
    const a = view?.connections?.find((a) => a.ref === ref);
    const incomplete = !task.tainted && !override && !!cfg?.model;
    const ready =
      !incomplete &&
      !!a &&
      taskReady(a, research) &&
      !a?.disabled &&
      !a?.locked &&
      !a?.planPaused &&
      (research && a?.researchModels?.length
        ? a.researchModels
        : a?.catalog?.models
      )?.some(
        (m) =>
          m.connectionRef === ref &&
          m.provider === a.provider &&
          m.method === a.authMethod &&
          !m.disabled &&
          !(a.authMethod === "local" && /cloud/i.test(m.id)) &&
          m.id === model &&
          m.selectable &&
          m.availability === "available",
      );
    if (!ready) routesReady = false;
    const account = (a && accountLabel(a)) || a?.provider || t("Unavailable");
    const destination = a?.capabilities?.destination;
    const path =
      (parents?.length ? parents.join(", ") + " → " : "") +
      (labels.get(n.id) ?? n.label);
    routeDetails.push(
      <p key={n.id}>
        {path} · {destination} ·{" "}
        {t(a?.capabilities?.pricing || "Unknown pricing")}
      </p>,
    );
    return (
      <li key={n.id} className="tsk-route">
        <span>{account}</span>
        <strong>{String(model || t("Choose model"))}</strong>
        {destination &&
          destination !== account &&
          a?.authMethod !== "local" && <small>{destination}</small>}
        {!ready && (
          <span role="alert">
            {path} · {t("Check route before activation")}
          </span>
        )}
      </li>
    );
  });
  return (
    <section
      className="tsk-permissions"
      aria-label={t(ai ? "Review Task AI" : "Review Task")}
    >
      <h2>{task.name}</h2>
      <dl className="settings-detail-kv">
        {[
          ["Schedule", formatTaskSchedule(task)],
          [
            "Runs",
            once
              ? t("Once")
              : limit
                ? remaining === 1
                  ? t("Once")
                  : Math.max(0, remaining) + " " + t("runs left")
                : !expires
                  ? t("Until revoked")
                  : null,
          ],
          ["Expires", expires > 0 ? taskExpiryLabel(expires) : null],
          ["Inputs", inputs.join(", ") || task.goalDomain],
          ["Actions", actions.join(", ") || task.attachments?.strategyId],
          [
            "Wallet",
            [
              binding.accountId || binding.walletHandle,
              binding.venue,
              binding.cluster,
              binding.symbol,
            ]
              .filter(Boolean)
              .join(" · "),
          ],
          ["Tools", tools.join(", ")],
          ["Recipients", binding.notificationChannels?.join(", ")],
          [
            "USD cap",
            task.constraints?.maxSpendUsd
              ? "$" + task.constraints.maxSpendUsd
              : undefined,
          ],
          [
            "Daily loss",
            task.constraints?.dailyLossCapUsd
              ? "$" + task.constraints.dailyLossCapUsd
              : undefined,
          ],
          ["Lamports", task.constraints?.maxSpendLamports],
        ].map(([k, v]) =>
          v ? (
            <div key={k}>
              <dt>{t(String(k))}</dt>
              <dd>{v}</dd>
            </div>
          ) : null,
        )}
      </dl>
      {ai && <ol className="tsk-routes">{routes}</ol>}
      {!research && task.goalObjective && <p>{task.goalObjective}</p>}
      {example && <p role="alert">{t("Examples run manually only.")}</p>}
      {!example && !research && !valid && (
        <p role="alert">
          {t(
            task.financialReview && !capped
              ? "Set a USD cap and an expiry or run limit."
              : "Review expiry and remaining runs before activation.",
          )}
        </p>
      )}
      {legacy && (
        <p role="alert">{t("Retired connection. Create a new Task.")}</p>
      )}
      {research && !legacy && !example && (
        <>
          {!valid && (
            <p role="alert">
              {t(
                "Set an objective, interval ≥ 60 s, expiry within 24 h, 1–24 runs and zero spend.",
              )}
            </p>
          )}
          <p className="tsk-no-spend">{t("No trades or paid fallback")}</p>
        </>
      )}
      <details className="trd-tech-details">
        <summary>{t("Details")}</summary>
        <p>
          {t("Approval")} · {t(task.approvalPolicy)}
        </p>
        {!tools.length && (
          <p>
            {t("Tools")} · {t("None")}
          </p>
        )}
        {routeDetails}
        {research && <p>{task.goalObjective}</p>}
        {research && !legacy && !example && (
          <>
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
          </>
        )}
      </details>
      <div className="tsk-options">
        <button type="button" className="wt-btn-soft" onClick={close}>
          {t("Cancel")}
        </button>
        {preapprove &&
          task.status === "draft" &&
          task.goalDomain === "trading" &&
          task.financialReview &&
          !task.tainted &&
          valid &&
          limit > 0 &&
          expires > 0 &&
          !legacy &&
          (!ai || routesReady) && (
            <button type="button" className="wt-btn-soft" onClick={preapprove}>
              {t("Approve for later")}
            </button>
          )}
        <button
          type="button"
          className="primary"
          aria-label={t("Confirm activation")}
          onClick={approve}
          disabled={!valid || legacy || (ai && !routesReady)}
        >
          {t("Activate")}
        </button>
      </div>
    </section>
  );
}
