import { useEffect, useState } from "react";
import {
  listAgentApprovals,
  resolveAgentApproval,
  type AgentApproval,
} from "../../agents-v2";
import { useCore } from "../../core";
import {
  workflowOrderDeadline,
  taskExpiryLabel,
  type UniversalTask,
  type TaskRun,
} from "../../tasks";
import { useUI } from "../../ui-preferences";
import { useOverlayToasts } from "../../workspace-notifications";

export function WorkflowOrderReview({
  task,
  run,
  refresh,
}: {
  task: UniversalTask;
  run: TaskRun;
  refresh: () => void;
}) {
  const core = useCore(),
    { t } = useUI();
  const { overlayQueue, dismissOverlay } = useOverlayToasts();
  const [rows, setRows] = useState<AgentApproval[]>([]),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [attempt, retry] = useState(0);
  const [now, tick] = useState(() => Date.now() / 1000);
  const ap = rows.find((row) => workflowOrderDeadline(task, run, row) > 0);
  const until = ap ? workflowOrderDeadline(task, run, ap) : 0;
  useEffect(() => {
    let ignore = false;
    listAgentApprovals({ request: core.request }, "pending", 200)
      .then((items) => {
        if (!ignore) {
          setRows(items);
          tick(Date.now() / 1000);
          if (!items.length) setError(t("Unavailable"));
        }
      })
      .catch(() => {
        if (!ignore) setError(t("Unavailable"));
      });
    return () => {
      ignore = true;
    };
  }, [core.request, attempt]);
  useEffect(() => {
    if (!ap) return;
    for (const item of overlayQueue)
      if (item.approvalId === ap.id) dismissOverlay(item.id);
  }, [ap, overlayQueue, dismissOverlay]);
  useEffect(() => {
    if (!until) return;
    const timer = window.setTimeout(
      () => tick(Date.now() / 1000),
      Math.max(0, until * 1000 - Date.now()) + 50,
    );
    return () => window.clearTimeout(timer);
  }, [until]);
  async function renew() {
    if (!ap || busy || Date.now() / 1000 < until) return;
    setBusy(true);
    try {
      await core.request(
        "tasks/" + encodeURIComponent(task.id) + "/refresh-review",
        "POST",
        { approvalId: ap.id },
      );
      setRows([]);
      retry((n) => n + 1);
      refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Unavailable"));
    } finally {
      setBusy(false);
    }
  }
  async function decide(choice: "approve" | "reject") {
    if (
      !ap ||
      busy ||
      Date.now() / 1000 >= until ||
      Date.now() / 1000 < ap.createdAt
    )
      return;
    setBusy(true);
    try {
      await resolveAgentApproval(core, ap.id, choice);
      setRows([]);
    } catch (e) {
      setRows([]);
      setError(e instanceof Error ? e.message : t("Unavailable"));
    } finally {
      setBusy(false);
      refresh();
    }
  }
  if (error)
    return (
      <div role="alert">
        {error}{" "}
        <button
          type="button"
          className="trade-mini-btn"
          onClick={() => {
            setError("");
            retry((n) => n + 1);
          }}
        >
          {t("Refresh")}
        </button>
      </div>
    );
  if (!ap) return null;
  return (
    <section className="tsk-section" aria-label={t("Review")}>
      <strong>{ap.summary}</strong>
      <div>
        {t("Expires")} · {taskExpiryLabel(until)}
      </div>
      <div className="trade-desk-actions">
        {now >= until || now < ap.createdAt ? (
          <>
            <span>{t("Expired")}</span>
            {now >= until && (
              <button
                type="button"
                className="trade-mini-btn"
                disabled={busy}
                onClick={() => void renew()}
              >
                {t("Refresh")}
              </button>
            )}
          </>
        ) : (
          <>
            <button
              type="button"
              className="trade-mini-btn"
              disabled={busy}
              onClick={() => void decide("reject")}
            >
              {t("Reject")}
            </button>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy}
              onClick={() => void decide("approve")}
            >
              {t("Approve & Execute")}
            </button>
          </>
        )}
      </div>
    </section>
  );
}
