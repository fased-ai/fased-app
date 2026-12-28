import { useEffect, useState } from "react";
import { Dialog } from "../../components/shared";
import { accountLabel } from "../../provider-signin-ui";
import { roleNames, type Role } from "../../ai-routes";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { type Connection } from "../../ai-connection";
import { taskAccessSummary, type TaskPermission } from "../../tasks";

type Impact = {
  profiles: string[] | null;
  chats: string[] | null;
  roles: Role[] | null;
  tasks?: TaskPermission[] | null;
};

export function AccessReview({
  view,
  review,
  model,
  busy,
  onClose,
  onConfirm,
}: {
  view: Connection;
  review: "disable" | "remove" | "sign-in-disconnect";
  model?: { id: string; name: string };
  busy: boolean;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const { t } = useUI();
  const { request } = useCore();
  const ref = view.ref;
  const modelId = model?.id;
  const [impact, setImpact] = useState<Impact | null>();
  useEffect(() => {
    let active = true;
    setImpact(undefined);
    request<Impact>("ai/connection", "POST", {
      action: "review-access",
      ref,
      modelId,
    }).then(
      (value) => {
        if (active) setImpact(value);
      },
      () => {
        if (active) setImpact(null);
      },
    );
    return () => {
      active = false;
    };
  }, [ref, modelId, request]);
  const action = t(
    review === "disable"
      ? "Disable"
      : review === "remove"
        ? "Remove"
        : "Disconnect",
  );
  const linked = [
    ...(impact?.roles ?? []).map(
      (role) => t("Preference") + " · " + t(roleNames[role]),
    ),
    ...(impact?.profiles ?? []).map((name) => t("Agent") + " · " + name),
    ...(impact?.chats ?? []).map((title) => t("Chat") + " · " + title),
  ];
  const tasks = impact?.tasks ?? [];
  const active = tasks.filter(
    (job) => job.status === "active" || job.startUntil,
  );
  const idle = tasks.length - active.length;
  return (
    <Dialog
      title={
        action + " · " + (model?.name || accountLabel(view) || view.provider)
      }
      onClose={onClose}
    >
      <div className="dialog-body">
        {impact ? (
          <>
            {review === "remove" && (
              <p>
                {t(
                  "Remove this saved connection from Fased? Your provider account and history will remain.",
                )}
              </p>
            )}
            {active.length > 0 && (
              <div className="provider-impact">
                <span>
                  {t("Tasks losing access")} · {active.length}
                </span>
                {active.map((job) => (
                  <div key={job.id}>
                    <strong>{job.name}</strong>
                    <small>
                      {job.routes?.some(
                        (r) =>
                          r.connectionRef === ref &&
                          (!modelId || r.model === modelId) &&
                          !r.inherited,
                      )
                        ? t("Node")
                        : t("Task")}{" "}
                      · {taskAccessSummary(job, t)}
                    </small>
                  </div>
                ))}
              </div>
            )}
            {(linked.length > 0 || idle > 0) && (
              <details>
                <summary>
                  {t("Assignments")} · {linked.length + idle}
                </summary>
                <div className="provider-impact">
                  {linked.map((line, i) => (
                    <div key={i}>{line}</div>
                  ))}
                  {tasks
                    .filter((job) => job.status !== "active" && !job.startUntil)
                    .map((job) => (
                      <div key={job.id}>
                        {t("Task")} · {job.name} · {t(job.status)}
                      </div>
                    ))}
                </div>
              </details>
            )}
            <p>
              {active.length || linked.length || idle
                ? t("No replacement will be selected.")
                : t("No linked chats, agents, preferences or Tasks.")}
            </p>
          </>
        ) : impact === null ? (
          <p role="alert">
            {t("Could not verify linked work. Refresh and try again.")}
          </p>
        ) : (
          <p role="status">{t("Checking linked work…")}</p>
        )}
        <div className="agent-actions">
          <button className="secondary" onClick={onClose}>
            {t("Cancel")}
          </button>
          <button
            className="primary"
            disabled={!impact || busy}
            onClick={onConfirm}
          >
            {action}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
