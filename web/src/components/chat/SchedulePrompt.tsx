import { useState } from "react";
import { Dialog } from "../shared";
import { RouteFields } from "../../pages/AIRoles";
import { useAIConnection } from "../../ai-connection";
import { useCore } from "../../core";
import {
  createUniversalTask,
  quickStartTask,
  taskConfirmation,
  promptDraft,
  type ResearchStep,
  type UniversalTask,
  type TaskRun,
} from "../../tasks";
import { useUI } from "../../ui-preferences";

export function SchedulePrompt({ value }: { value: string }) {
  const { t } = useUI(),
    core = useCore();
  const [text, edit] = useState<string>(),
    [minutes, setMinutes] = useState(60),
    [pin, pick] = useState({ connectionRef: "", model: "" }),
    [busy, setBusy] = useState(false),
    [error, fail] = useState(""),
    [saved, done] = useState<UniversalTask>(),
    [result, setResult] = useState("");
  const { view } = useAIConnection();
  const remote = view?.connections?.find(
    (a) =>
      a.ref === pin.connectionRef &&
      a.researchModels?.some(
        (m) => m.id === pin.model && !m.disabled && m.selectable,
      ),
  );
  async function runExample() {
    if (busy || result || !saved || !remote || !saved.policyHash) return;
    setBusy(true);
    try {
      const { run } = await core.request<{ run: TaskRun }>(
        "tasks/" + encodeURIComponent(saved.id) + "/run",
        "POST",
        {
          example: {
            policy: saved.policyHash,
            ref: pin.connectionRef,
            model: pin.model,
          },
        },
      );
      setResult(run.status);
    } catch {
      setResult("Check run history");
    } finally {
      setBusy(false);
    }
  }
  const [steps, setSteps] = useState<ResearchStep[]>([{ kind: "generation" }]);
  const [source, setSource] = useState(0),
    [sample, setSample] = useState("");
  const script = source === 1,
    [scriptId, setId] = useState(""),
    [symbol, setSymbol] = useState("");
  const [standard, setStandard] = useState(false);
  async function save(start = false) {
    if (busy || text === undefined) return;
    setBusy(true);
    try {
      const draft = await createUniversalTask(
        core,
        promptDraft(text, pin, minutes * 60, {
          steps,
          ...(source === 2 ? { sample } : {}),
          ...(script ? { scriptId, symbol, interval: "5m" } : {}),
        }),
      );
      if (draft.status !== "draft")
        throw Error("Check Task status before continuing.");
      done(draft);
      if (start) {
        try {
          setResult(
            (await quickStartTask(core, draft.id, draft.policyHash))
              ? "Active"
              : "Review in Tasks",
          );
        } catch {
          setResult("Check Task status");
        }
      }
    } catch (e) {
      fail(String(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <button
        type="button"
        className="cht-model-action"
        disabled={!value.trim()}
        onClick={() => {
          edit(value);
          setStandard(false);
          void taskConfirmation(core)
            .then((m) => setStandard(m === "standard"))
            .catch(() => setStandard(false));
          done(undefined);
          setResult("");
          fail("");
          setSteps([{ kind: "generation" }]);
          setSource(0);
          setSample("");
          setSymbol("");
          setId("");
          pick({ connectionRef: "", model: "" });
        }}
      >
        {t("Schedule this prompt")}
      </button>
      {text !== undefined && (
        <Dialog
          title={t("Schedule this prompt")}
          onClose={() => {
            if (!busy) edit(undefined);
          }}
        >
          <div className="dialog-body">
            {saved ? (
              <>
                {source === 2 && remote ? (
                  <section>
                    <strong>Google · {pin.model}</strong>
                    <p>{text}</p>
                    <blockquote>{sample}</blockquote>
                    <p>{t("Masked · one request · $0")}</p>
                    {result ? (
                      <p role="status">{t(result)}</p>
                    ) : (
                      <button
                        type="button"
                        disabled={busy}
                        onClick={runExample}
                      >
                        {t("Send once")}
                      </button>
                    )}
                  </section>
                ) : (
                  <p role="status">
                    {t(
                      result ||
                        "Inactive draft saved. Edit and approve separately in Tasks.",
                    )}
                  </p>
                )}
                <a href="#tasks" onClick={() => edit(undefined)}>
                  {t("Open Tasks")}
                </a>
              </>
            ) : (
              <fieldset
                disabled={busy}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && e.target instanceof HTMLInputElement)
                    e.preventDefault();
                }}
              >
                <label>
                  {t("Research prompt")}
                  <textarea
                    value={text}
                    onChange={(e) => edit(e.target.value)}
                  />
                </label>
                <div className="tsk-options">
                  {["News", "FasedScript", "Example"].map((name, i) => (
                    <button
                      className="wt-btn-soft"
                      type="button"
                      key={name}
                      aria-pressed={source === i}
                      onClick={() => setSource(i)}
                    >
                      {t(name)}
                    </button>
                  ))}
                </div>
                {source === 2 && (
                  <label>
                    {t("Headline")}
                    <input
                      value={sample}
                      maxLength={240}
                      onChange={(e) => setSample(e.target.value)}
                    />
                  </label>
                )}
                {script && (
                  <>
                    <label>
                      {t("Script ID")}
                      <input
                        value={scriptId}
                        onChange={(e) => setId(e.target.value)}
                      />
                    </label>
                    <label>
                      {t("Symbol")} · {t("Closed bars")} 5m
                      <input
                        value={symbol}
                        onChange={(e) => setSymbol(e.target.value)}
                      />
                    </label>
                  </>
                )}
                {steps.map((step, i) => {
                  function change(patch: Partial<ResearchStep>) {
                    setSteps(
                      steps.map((item, j) =>
                        i === j ? { ...item, ...patch } : item,
                      ),
                    );
                  }
                  return (
                    <div key={i} className="wt-form-stack">
                      <div className="tsk-options">
                        {(
                          ["analysis", "classification", "generation"] as const
                        ).map((kind) => (
                          <button
                            key={kind}
                            type="button"
                            className="wt-btn-soft"
                            aria-pressed={step.kind === kind}
                            onClick={() => change({ kind })}
                          >
                            {kind === "analysis"
                              ? t("AI analysis")
                              : kind === "classification"
                                ? t("AI classification")
                                : t("AI generation")}
                          </button>
                        ))}
                        {i > 0 && (
                          <button
                            type="button"
                            aria-label={t("Remove node")}
                            onClick={() =>
                              setSteps(steps.filter((_, j) => j !== i))
                            }
                          >
                            ×
                          </button>
                        )}
                      </div>
                      <RouteFields
                        scheduled
                        example={source === 2}
                        research
                        pin={
                          i === 0
                            ? pin
                            : (step.pin ?? { connectionRef: "", model: "" })
                        }
                        onPick={
                          i === 0
                            ? pick
                            : (v) =>
                                change({ pin: v.connectionRef ? v : undefined })
                        }
                        empty={t(i === 0 ? "Choose model" : "Use Task model")}
                      />
                    </div>
                  );
                })}
                {steps.length < 3 && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => setSteps([...steps, { kind: "generation" }])}
                  >
                    + {t("Add node")}
                  </button>
                )}
                <label>
                  {t("Interval in minutes")}
                  <input
                    type="number"
                    min={1}
                    max={720}
                    value={minutes}
                    onChange={(e) => setMinutes(Number(e.target.value))}
                  />
                </label>
                <p>
                  {source === 2 ? t("Manual · $0") : t("6 runs · 24h · $0")}
                </p>
                {error && <p role="alert">{error}</p>}
                <button
                  type="button"
                  aria-label={t("Save inactive draft")}
                  disabled={!pin.model || !text.trim()}
                  onClick={() => void save()}
                >
                  {t("Save")}
                </button>
                {standard &&
                  source !== 2 &&
                  steps.every((step) =>
                    view?.connections?.some(
                      (a) =>
                        a.ref === (step.pin ?? pin).connectionRef &&
                        a.provider === "local" &&
                        a.authMethod === "local",
                    ),
                  ) && (
                    <button
                      type="button"
                      className="primary"
                      disabled={!pin.model || !text.trim()}
                      onClick={() => void save(true)}
                    >
                      {t("Start")}
                    </button>
                  )}
              </fieldset>
            )}
          </div>
        </Dialog>
      )}
    </>
  );
}
