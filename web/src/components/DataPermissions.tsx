import type { Sharing } from "./PermissionsPanel";
import { useState } from "react";
import { Shield } from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import type { DataTarget } from "../workspace-route";
import { useAIConnection, type Connection } from "../ai-connection";
import { ModelPicker } from "../pages/AIConnectionPickers";

export type ConversationContext = NonNullable<DataTarget["context"]>;
type Use = DataTarget["purpose"];
const uses = { chat: "Chat", governor: "Tasks", probe: "Test" };
const categories = {
  public: ["Markets & news", "Full"],
  identity: ["Wallets & accounts", "Masked"],
  financial: ["Balances & positions", "Masked"],
  orders: ["Orders", "Masked"],
  journal: ["Journal", "Ask"],
  strategies: ["Strategies", "Ask"],
  files: ["Files", "Ask"],
  context: ["History & memory", "Masked"],
} as const;
type Category = keyof typeof categories;
type Review = {
  destination: string;
  cost: string;
  review: string;
  approved: boolean;
  until: string;
  classes: Record<string, string>;
};

// Point-of-use links carry a preview, never a grant or a change of model.
export function DataAccessLink({
  connectionRef,
  model,
  scheduled,
  context,
}: {
  connectionRef: string;
  model: string;
  scheduled?: boolean;
  context?: ConversationContext;
}) {
  const { openSettingsModal } = useWorkspace();
  const { t } = useUI();
  if (!connectionRef || !model) return null;
  return (
    <button
      type="button"
      className="wt-icon-btn"
      title={t("Permissions")}
      aria-label={t("Permissions")}
      onClick={() =>
        openSettingsModal("permissions", {
          connectionRef,
          model,
          purpose: scheduled ? "governor" : "chat",
          context,
        })
      }
    >
      <Shield size={15} />
    </button>
  );
}

export function DataPermissions({
  target,
  grants,
  onSaved,
  onPick,
}: {
  target?: DataTarget;
  grants: Sharing[];
  onSaved: () => void;
  onPick: () => void;
}) {
  const { view, core } = useAIConnection();
  const { t } = useUI();
  const [choice, setChoice] = useState<DataTarget>(
    target ?? { connectionRef: "", model: "", purpose: "chat" },
  );
  const { connectionRef, model, purpose } = choice;
  const account =
    view?.connections?.find((a) => a.ref === connectionRef) ??
    (view?.ref === connectionRef ? view : undefined);
  const grant = grants.find(
    (g) =>
      g.connectionRef === connectionRef &&
      g.model === model &&
      g.purpose === purpose,
  );
  const scheduled = purpose === "governor";
  return (
    <section className="perm-data">
      <div className="perm-uses" role="group" aria-label={t("Data")}>
        {(Object.keys(uses) as Use[]).map((key) => (
          <button
            type="button"
            key={key}
            aria-pressed={purpose === key}
            onClick={() => {
              if (key !== purpose)
                setChoice({ connectionRef, model, purpose: key });
            }}
          >
            {t(uses[key])}
          </button>
        ))}
        {target && (
          <button
            type="button"
            onClick={() => {
              onPick();
              setChoice({ connectionRef: "", model: "", purpose });
            }}
          >
            {t("All accounts")}
          </button>
        )}
      </div>
      <ModelPicker
        pin={{ connectionRef, model }}
        scheduled={scheduled}
        research={scheduled}
        empty="Choose model"
        onPick={(pin) => {
          onPick();
          setChoice({ ...pin, purpose });
        }}
      />
      {model &&
        connectionRef &&
        (account &&
        !account.locked &&
        !account.disabled &&
        !account.planPaused ? (
          <SharingEditor
            key={JSON.stringify([
              core.instanceId,
              connectionRef,
              model,
              purpose,
              account.capabilities?.destination,
              grant?.review,
            ])}
            grant={grant}
            choice={choice}
            account={account}
            onSaved={onSaved}
          />
        ) : (
          <span>{t("Unavailable")}</span>
        ))}
    </section>
  );
}

function SharingEditor({
  choice,
  grant,
  account,
  onSaved,
}: {
  choice: DataTarget;
  grant?: Sharing;
  account: Connection;
  onSaved: () => void;
}) {
  const { core } = useAIConnection();
  const { t } = useUI();
  const { context, purpose, connectionRef, model } = choice;
  const [tools, setTools] = useState(
    !!grant?.tools && context?.toolsEnabled !== false,
  );
  const [exact, setExact] = useState(!!grant?.exact);
  const [exclude, setExclude] = useState<Partial<Record<Category, boolean>>>(
    grant?.exclude ?? {},
  );
  const minimal = exclude.context || exclude.public;
  function choose(key: Category, value: string) {
    setReview(undefined);
    setError(false);
    if (key === "financial") setExact(value === "Full");
    if (value === "Off") setTools(false);
    setExclude((prev) => ({ ...prev, [key]: value === "Off" }));
  }
  const [review, setReview] = useState<Review>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  const local = account.provider === "local" && account.authMethod === "local";
  const [maskLocal, setMaskLocal] = useState(!!grant);
  const privateRoute = account.provider === "private-gpu" || local;
  const mode = privateRoute ? "private" : exact ? "custom" : "redacted";
  async function check(confirm: boolean) {
    setBusy(true);
    setError(false);
    try {
      const result = await core.request<Review>("agents/v2/ai-privacy", "PUT", {
        connectionRef,
        model,
        purpose,
        mode,
        tools,
        exact,
        exclude: { ...exclude, context: !!minimal },
        review: confirm ? review?.review : undefined,
      });
      setReview(result);
      if (confirm) onSaved();
    } catch {
      setReview(undefined);
      setError(true);
    } finally {
      setBusy(false);
    }
  }
  const destination = review?.destination || account.capabilities?.destination;
  return (
    <>
      {context && !minimal && (
        <details>
          <summary>
            {t("Context")} · {context.historyCount} {t("messages")}
          </summary>
          {context.message && <p>{context.message}</p>}
          {context.bars && <pre>{context.bars}</pre>}
          {context.chart && <p>{t("Chart image")}</p>}
          <p>{t("Thread history and relevant memory")}</p>
        </details>
      )}
      <div className="perm-line">
        <span>{t("Destination")}</span>
        <strong>{destination || t("Unavailable")}</strong>
      </div>
      <div className="perm-line">
        <span>{t("Format")}</span>
        <strong>
          {t(
            local
              ? maskLocal
                ? "Masked"
                : "Local only"
              : privateRoute
                ? "Private"
                : exact
                  ? "Exact amounts"
                  : "Masked",
          )}
        </strong>
      </div>
      {local && (
        <label>
          <input
            type="checkbox"
            disabled={busy}
            checked={maskLocal}
            onChange={(e) => {
              setReview(undefined);
              setMaskLocal(e.target.checked);
              setExclude({});
              setTools(false);
            }}
          />
          {t("Mask locally")}
        </label>
      )}
      {(!local || maskLocal) &&
        purpose === "chat" &&
        !Object.values(exclude).some(Boolean) &&
        context?.toolsEnabled !== false && (
          <label>
            <input
              type="checkbox"
              disabled={busy}
              checked={tools}
              onChange={(e) => {
                setReview(undefined);
                setTools(e.target.checked);
              }}
            />
            {t("Tool results")}
          </label>
        )}
      {(!local || maskLocal) && purpose !== "probe" && (
        <div className="perm-categories">
          {(Object.keys(categories) as Category[]).map((key) => {
            const [label, standard] = categories[key];
            const categoryLabel =
              key === "context" && purpose === "governor"
                ? "Task inputs"
                : label;
            const options = ["Off", standard];
            if (key === "financial" && !privateRoute && purpose === "chat")
              options.push("Full");
            const required =
              purpose === "governor" && (key === "public" || key === "context");
            const value =
              review?.classes[key] ??
              (exclude[key] || (key === "context" && minimal)
                ? "Off"
                : key === "financial" && exact
                  ? "Full"
                  : standard);
            return (
              <div className="perm-line" key={key}>
                <span>{t(categoryLabel)}</span>
                <div
                  className="perm-uses"
                  role="group"
                  aria-label={t(categoryLabel)}
                >
                  {options.map((option) => (
                    <button
                      type="button"
                      key={option}
                      disabled={
                        busy ||
                        required ||
                        (key === "context" && exclude.public)
                      }
                      aria-pressed={
                        value.toLowerCase() === option.toLowerCase()
                      }
                      onClick={() => choose(key, option)}
                    >
                      {t(option)}
                    </button>
                  ))}
                </div>
              </div>
            );
          })}
          <div className="perm-line">
            <span>{t("Secrets")}</span>
            <strong>{t("Always off")}</strong>
          </div>
        </div>
      )}
      {review && (
        <div className="perm-preview">
          <strong>
            {t(
              purpose === "probe"
                ? "Test message only"
                : purpose === "chat"
                  ? minimal
                    ? "Current message only"
                    : "Messages and selected context"
                  : "All matching jobs · instructions and inputs",
            )}
          </strong>
          <span>{review.cost}</span>
        </div>
      )}
      {error && <span role="alert">{t("Check the account and model.")}</span>}
      {(!local || maskLocal) && (
        <div className="perm-actions">
          {review?.approved ? (
            <span role="status">
              {t("Approved until")}{" "}
              {new Date(review.until).toLocaleTimeString()}
            </span>
          ) : (
            <button
              type="button"
              className="f-btn"
              disabled={busy || !destination}
              onClick={() => check(!!review)}
            >
              {t(review ? "Allow · 1h" : "Preview")}
            </button>
          )}
        </div>
      )}
    </>
  );
}
