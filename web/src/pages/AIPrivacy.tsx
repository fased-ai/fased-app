import { Dialog } from "../components/shared";
import { Shield } from "../icons";
import { accountLabel } from "../provider-signin-ui";
import { useState } from "react";
import { useAIConnection } from "../ai-connection";
import { useUI } from "../ui-preferences";

type Review = {
  instance: string;
  destination: string;
  provider: string;
  method: string;
  cost: string;
  review: string;
  approved: boolean;
  until: string;
};
const purposes = {
  chat: "Chat and agents",
  governor: "Tasks and workflows",
  classify: "Classification",
  translate: "Translation",
  news_thesis: "News analysis",
  prompt: "Background prompts",
  probe: "Connection test",
};
const modes = {
  local: "Local only",
  private: "Private remote",
  redacted: "Redacted cloud",
  custom: "Custom disclosure",
};

export function AIPrivacy({
  connectionRef,
  model,
  scheduled = false,
}: {
  connectionRef: string;
  model: string;
  scheduled?: boolean;
}) {
  const { core, view } = useAIConnection();
  const account = view?.connections?.find((a) => a.ref === connectionRef);
  if (!connectionRef || !model) return null;
  return (
    <Disclosure
      key={JSON.stringify([core.instanceId, connectionRef, model, scheduled])}
      connectionRef={connectionRef}
      model={model}
      scheduled={scheduled}
      provider={account?.provider}
      name={
        (account && accountLabel(account)) || account?.provider || "Unavailable"
      }
    />
  );
}
function Disclosure({
  connectionRef,
  model,
  scheduled,
  name,
  provider,
}: {
  provider?: string;
  connectionRef: string;
  model: string;
  scheduled: boolean;
  name: string;
}) {
  const { core } = useAIConnection();
  const { t } = useUI();
  const [open, setOpen] = useState(false);
  const [purpose, setPurpose] = useState(scheduled ? "governor" : "chat");
  const [mode, setMode] = useState("local");
  const [tools, setTools] = useState(false);
  const [exact, setExact] = useState(false);
  const [review, setReview] = useState<Review>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  function reset() {
    setReview(undefined);
    setSaved(false);
    setError("");
  }
  async function check(confirm: boolean) {
    setBusy(true);
    setError("");
    try {
      const result = await core.request<Review>("agents/v2/ai-privacy", "PUT", {
        connectionRef,
        model,
        purpose,
        mode,
        tools: mode !== "local" && purpose === "chat" && tools,
        exact: mode === "custom" && exact,
        review: confirm ? review?.review : undefined,
      });
      setReview(result);
      setSaved(confirm);
    } catch {
      setReview(undefined);
      setError(
        t(
          "Check the account and model. Private remote requires a local model on the selected server. Cloud accounts require cloud disclosure.",
        ),
      );
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <button
        type="button"
        className="wt-icon-btn"
        aria-label={t("Privacy mode")}
        title={t("Privacy mode")}
        onClick={() => setOpen(true)}
      >
        <Shield size={15} />
      </button>
      {open && (
        <Dialog
          className="wt-modal-compact ai-permissions"
          title={t("Privacy mode")}
          onClose={() => {
            if (!busy) {
              setOpen(false);
              reset();
            }
          }}
        >
          <div className="dialog-body ai-disclosure">
            <p>
              {name} · {model} ·{" "}
              {t(
                core.connection?.location === "remote"
                  ? "Remote server"
                  : "This computer",
              )}
            </p>
            <p>
              {t(
                "Local only by default. Each approval applies to this account, model and purpose for one hour or until restart. Select Local only and confirm to revoke it.",
              )}
            </p>
            <fieldset disabled={busy}>
              <legend>{t("Purpose")}</legend>
              {Object.entries(purposes).map(([key, label]) => (
                <button
                  type="button"
                  key={key}
                  aria-pressed={purpose === key}
                  onClick={() => {
                    reset();
                    setPurpose(key);
                    setTools(false);
                  }}
                >
                  {t(label)}
                </button>
              ))}
            </fieldset>
            <fieldset disabled={busy}>
              <legend>{t("Privacy mode")}</legend>
              {Object.entries(modes)
                .filter(
                  ([k]) =>
                    k === "local" ||
                    (provider === "private-gpu"
                      ? k === "private"
                      : k !== "private" || provider === "local"),
                )
                .map(([key, label]) => (
                  <button
                    type="button"
                    key={key}
                    aria-pressed={mode === key}
                    onClick={() => {
                      reset();
                      setMode(key);
                      setExact(false);
                      setTools(false);
                    }}
                  >
                    {t(label)}
                  </button>
                ))}
            </fieldset>
            {mode !== "local" && purpose === "chat" && (
              <label>
                <input
                  type="checkbox"
                  disabled={busy}
                  checked={tools}
                  onChange={(e) => {
                    reset();
                    setTools(e.target.checked);
                  }}
                />
                {t("Include approved tool definitions and filtered results")}
              </label>
            )}
            {mode === "custom" && (
              <label>
                <input
                  type="checkbox"
                  disabled={busy}
                  checked={exact}
                  onChange={(e) => {
                    reset();
                    setExact(e.target.checked);
                  }}
                />
                {t("Include exact financial values")}
              </label>
            )}
            <button type="button" disabled={busy} onClick={() => check(false)}>
              {t("Review disclosure")}
            </button>
            {error && <p role="alert">{error}</p>}
            {review && (
              <div role="status">
                {mode === "local" ? (
                  <p>
                    {t(
                      "Keep inference on the selected instance. Block this cloud route.",
                    )}
                  </p>
                ) : (
                  <>
                    <p>
                      {review.instance} → {review.provider} ·{" "}
                      {review.destination} · {review.method} · {review.cost}
                    </p>
                    <p>
                      {t(
                        purpose === "chat"
                          ? "Message, thread history, profile instructions, recalled memory and selected workspace context."
                          : purpose === "probe"
                            ? "Only a test ping and its reply instruction."
                            : "Job instructions and selected input data. All jobs with this model and purpose share this choice.",
                      )}
                    </p>
                    <p>
                      {t(
                        "External content is untrusted. Credentials and sensitive URLs are withheld. Accounts use aliases. Remote images are blocked.",
                      )}{" "}
                      {!exact &&
                        t(
                          "Financial values are withheld or shown as percentages and risk units.",
                        )}
                    </p>
                  </>
                )}
                {review.approved ? (
                  <p>
                    {t("Approved until")}{" "}
                    {new Date(review.until).toLocaleTimeString()}
                  </p>
                ) : saved ? (
                  <p>{t("Local only confirmed")}</p>
                ) : (
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => check(true)}
                  >
                    {t(
                      mode === "local"
                        ? "Confirm local only"
                        : "Approve for one hour",
                    )}
                  </button>
                )}
              </div>
            )}
          </div>
        </Dialog>
      )}
    </>
  );
}
