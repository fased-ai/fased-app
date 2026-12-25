import { useEffect, useState } from "react";
import { Dialog } from "../../components/shared";
import { accountLabel } from "../../provider-signin-ui";
import { roleNames, type Role } from "../../ai-routes";
import type { ProviderSetup } from "./useProviderSetup";
type Impact = {
  profiles: string[] | null;
  chats: string[] | null;
  roles: Role[] | null;
  tasks?: { name: string; grant: boolean }[] | null;
};

export function AccessReview({ setup }: { setup: ProviderSetup }) {
  const { view, review, core, uiText: t, setReview } = setup;
  const [impact, setImpact] = useState<Impact | null>();
  const ref = view?.ref;
  useEffect(() => {
    if (!ref) return;
    let active = true;
    core
      .request<Impact>("ai/connection", "POST", {
        action: "review-access",
        ref,
      })
      .then(
        (v) => {
          if (active) setImpact(v);
        },
        () => {
          if (active) setImpact(null);
        },
      );
    return () => {
      active = false;
    };
  }, [ref, core.request]);
  if (!view || !ref || !review) return null;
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
    ...(impact?.tasks ?? []).map(
      (task) =>
        t("Task") +
        " · " +
        task.name +
        (task.grant ? " · " + t("Grant attached") : ""),
    ),
  ];
  return (
    <Dialog
      title={action + " · " + (accountLabel(view) || setup.providerName)}
      onClose={() => setReview(null)}
    >
      <div className="dialog-body">
        {impact ? (
          <>
            <p>
              {t(
                review === "remove"
                  ? "Remove this saved connection from Fased? Your provider account and history will remain."
                  : "This connection will stop serving linked work.",
              )}
            </p>
            {linked.length ? (
              <>
                <p>
                  {t(
                    "Review these assignments before continuing. No replacement will be selected.",
                  )}
                </p>
                <ul className="provider-impact">
                  {linked.map((line, i) => (
                    <li key={i}>{line}</li>
                  ))}
                </ul>
              </>
            ) : (
              <p>{t("No linked chats, agents, preferences or Tasks.")}</p>
            )}
          </>
        ) : impact === null ? (
          <p role="alert">
            {t("Could not verify linked work. Refresh and try again.")}
          </p>
        ) : (
          <p role="status">{t("Checking linked work…")}</p>
        )}
        <div className="agent-actions">
          <button className="secondary" onClick={() => setReview(null)}>
            {t("Cancel")}
          </button>
          <button
            className="primary"
            disabled={!impact || setup.busy}
            onClick={() => {
              setReview(null);
              if (review === "disable")
                void setup.toggleAccountEnabled(ref, true);
              else void setup.change(review);
            }}
          >
            {action}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
