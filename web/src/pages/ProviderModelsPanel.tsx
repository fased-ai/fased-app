import { Dialog, ToggleSwitch } from "../components/shared";
import { useState, useEffect } from "react";
import { useCore } from "../core";
import { testIntelConnector } from "../news";
import {
  catalogExpired,
  chatProbeStatus,
  codexModelCount,
} from "../provider-signin-ui";
import { useUI } from "../ui-preferences";
import { useAIConnection, type Connection } from "../ai-connection";
import { AccessReview } from "./ai-connection/AccessReview";
import { RefreshCw } from "../icons";

export function ProviderModelsPanel({
  view,
  provider,
  busy,
  onRefresh,
  onUnlock,
}: {
  view: Connection;
  provider: string;
  busy: boolean;
  onRefresh: () => void;
  onUnlock: () => void;
}) {
  const { t: uiText } = useUI();
  const core = useCore();
  const { refresh } = useAIConnection();
  const [review, setReview] = useState<string>();
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  async function setEnabled(modelId: string, enabled: boolean) {
    setSaving(true);
    setFailed(false);
    try {
      await core.request("ai/connection", "POST", {
        action: "set-model-enabled",
        ref: view.ref,
        modelId,
        disabled: !enabled,
      });
      if (!(await refresh())) setFailed(true);
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
    }
  }
  const codex = view.binary === "codex" && view.authMethod === "cli";
  const [now, setNow] = useState(() => Date.now() / 1000);
  useEffect(() => {
    if (!codex) return;
    const timer = setInterval(() => setNow(Date.now() / 1000), 1000);
    return () => clearInterval(timer);
  }, [codex]);
  const count = codexModelCount(view, Math.max(now, Date.now() / 1000));
  const expired = catalogExpired(view);
  const available = (m: NonNullable<Connection["catalog"]>["models"][number]) =>
    m.connectionRef === view.ref &&
    m.provider === provider &&
    m.method === view.authMethod &&
    m.availability !== "hidden";
  const catalog = (view.catalog?.models ?? []).filter(available);
  const research = (view.researchModels ?? []).filter(available);
  const researchIds = new Set(research.map((m) => m.id));
  const models = [
    ...catalog,
    ...research.filter((m) => !catalog.some((c) => c.id === m.id)),
  ];
  const selected = models.find((m) => m.id === review);
  const enabledCount = models.filter((m) => m.selectable && !m.disabled).length;
  if (view.disabled || view.planPaused) return null;
  if (view.locked)
    return (
      <section className="provider-models" aria-label={uiText("Models")}>
        <button
          type="button"
          className="secondary"
          disabled={busy || saving}
          onClick={onUnlock}
        >
          {uiText("Unlock")}
        </button>
      </section>
    );
  return (
    <section className="provider-models" aria-label={uiText("Models")}>
      <header>
        <h3>
          {uiText("Models")}
          {models.length ? " (" + models.length + ")" : ""}
        </h3>
        <button
          type="button"
          className="icon-button"
          aria-label={uiText("Refresh")}
          title={uiText("Refresh")}
          disabled={busy || saving}
          onClick={onRefresh}
        >
          <RefreshCw size={15} className={busy ? "spin" : ""} />
        </button>
      </header>
      {selected && (
        <AccessReview
          key={selected.id}
          view={view}
          model={selected}
          review="disable"
          busy={busy || saving || !!selected.disabled}
          onClose={() => setReview(undefined)}
          onConfirm={() => {
            setReview(undefined);
            void setEnabled(selected.id, false);
          }}
        />
      )}
      {!models.length && (
        <p className="field-note">
          {uiText(
            view.catalog?.state === "loading"
              ? "Loading…"
              : "Refresh to check available models.",
          )}
        </p>
      )}
      {codex ? (
        <CodexDiagnostics
          key={[view.ref, view.model, view.catalog?.fetchedAt, count].join(":")}
          view={view}
          count={count}
          now={now}
          busy={busy}
        />
      ) : null}
      {models.length > 0 && (
        <>
          <small>
            {expired
              ? uiText("Stale")
              : enabledCount < models.length
                ? uiText("{count} of {total} enabled")
                    .replace("{count}", String(enabledCount))
                    .replace("{total}", String(models.length))
                : ""}
          </small>
          {failed && (
            <p role="alert">
              {uiText(
                "Could not save model preference. Refresh and try again.",
              )}
            </p>
          )}
          <ul>
            {models.map((m) => {
              const researchReady = researchIds.has(m.id);
              const selectable =
                researchReady ||
                (m.selectable &&
                  (!codex ||
                    (count > 0 &&
                      m.method === "cli" &&
                      m.availability === "available")));
              const state =
                expired || m.availability === "stale" ? "stale" : "unavailable";
              return (
                <li key={m.id}>
                  <span>
                    {m.name}
                    {researchReady && <small> · {uiText("Research")}</small>}
                    {m.replacement && " → " + m.replacement}
                  </span>
                  {(!expired || researchReady) &&
                  (selectable ||
                    (m.disabled && m.availability === "available")) ? (
                    <ToggleSwitch
                      hideLabel
                      label={uiText("Enable") + " " + m.name}
                      checked={!m.disabled}
                      disabled={busy || saving}
                      onChange={(on) =>
                        on ? void setEnabled(m.id, true) : setReview(m.id)
                      }
                    />
                  ) : (
                    <span className="provider-model-pill" data-state={state}>
                      {uiText(
                        expired || m.availability === "stale"
                          ? "Stale"
                          : m.availability === "currency-unsupported"
                            ? "Pricing unavailable"
                            : m.availability || "Unavailable",
                      )}
                    </span>
                  )}
                </li>
              );
            })}
          </ul>
        </>
      )}
    </section>
  );
}

function CodexDiagnostics({
  view,
  count,
  now,
  busy,
}: {
  view: Connection;
  count: number;
  now: number;
  busy: boolean;
}) {
  const core = useCore();
  const { t } = useUI();
  const [result, setResult] = useState("");
  const [open, setOpen] = useState(false);
  const [testing, setTesting] = useState(false);
  const catalog = view.catalog;
  const windows =
    catalog?.rateWindows?.filter(
      (w) => w.resetsAt > now && catalog.expiresAt! > now,
    ) ?? [];
  const limit = windows.some((w) => w.usedPercent >= 100);
  async function testChat() {
    setResult("");
    setTesting(true);
    try {
      const r = await testIntelConnector(core, {
        target: "ai_provider",
        accountRef: view.ref,
        provider: "openai",
        model: view.model,
      });
      const status = chatProbeStatus(r);
      setResult(
        status === "Chat verified"
          ? t(status) + " · " + r.latencyMs + " ms"
          : t(status),
      );
    } catch {
      setResult(t("Chat test failed"));
    } finally {
      setTesting(false);
    }
  }
  if (!count || !view.model) return null;
  const usage = windows.reduce<(typeof windows)[number] | undefined>(
    (max, w) => (!max || max.usedPercent < w.usedPercent ? w : max),
    undefined,
  );
  return (
    <div className="provider-meter" data-testid="codex-diagnostics">
      <div className="provider-usage">
        <strong>{view.model}</strong>
        {usage && (
          <span title={t("Quota used and reset time")}>
            <meter
              min={0}
              max={100}
              value={usage.usedPercent}
              aria-label={t("Quota used and reset time")}
            />{" "}
            {t("{percent}% used").replace(
              "{percent}",
              String(usage.usedPercent),
            )}
          </span>
        )}
      </div>
      <button
        type="button"
        className="wt-icon-btn"
        aria-label={t("Diagnostics")}
        title={t("Diagnostics")}
        onClick={() => setOpen(true)}
      >
        ⓘ
      </button>
      {open && (
        <Dialog
          className="wt-modal-compact"
          title={t("Diagnostics")}
          onClose={() => setOpen(false)}
        >
          <div className="dialog-body">
            <p>
              {t("Verified Chat models")} ({count})
            </p>
            <p>{t("Quota used and reset time")}</p>
            {!windows.length && <p>{t("Unavailable")}</p>}
            {windows.map((w, i) => (
              <p key={i}>
                {w.windowDurationMins / 60} h · {w.usedPercent}% ·{" "}
                {new Date(w.resetsAt * 1000).toLocaleString(undefined, {
                  timeZoneName: "short",
                })}
              </p>
            ))}

            <button
              type="button"
              className="secondary"
              aria-label={t("Test Chat") + " · " + view.model}
              title={t(
                "No MCP tools granted for this test. Send only a ping to OpenAI.",
              )}
              disabled={busy || testing || limit}
              onClick={() => void testChat()}
            >
              {t("Test")}
            </button>
            {(testing || result) && (
              <p role="status">{testing ? t("Testing…") : result}</p>
            )}
          </div>
        </Dialog>
      )}
    </div>
  );
}
