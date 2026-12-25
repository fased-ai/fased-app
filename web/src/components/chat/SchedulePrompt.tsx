import { useState } from "react";
import { Dialog } from "../shared";
import { RouteFields } from "../../pages/AIRoles";
import { useCore } from "../../core";
import {
  createUniversalTask,
  promptDraft,
  type ResearchStep,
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
    [saved, done] = useState(false);
  const [steps, setSteps] = useState<ResearchStep[]>([{ kind: "generation" }]);
  const [script, setScript] = useState(false),
    [scriptId, setId] = useState(""),
    [symbol, setSymbol] = useState("");
  async function save() {
    if (busy || text === undefined) return;
    setBusy(true);
    try {
      const draft = await createUniversalTask(
        core,
        promptDraft(text, pin, minutes * 60, {
          steps,
          ...(script ? { scriptId, symbol, interval: "5m" } : {}),
        }),
      );
      if (draft.status !== "draft")
        throw Error("Check Task status before continuing.");
      done(true);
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
          done(false);
          fail("");
          setSteps([{ kind: "generation" }]);
          setScript(false);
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
                <p role="status">
                  {t(
                    "Inactive draft saved. Edit and approve separately in Tasks.",
                  )}
                </p>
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
                  {["News", "FasedScript"].map((name, i) => (
                    <button
                      className="wt-btn-soft"
                      type="button"
                      key={name}
                      aria-pressed={script === !!i}
                      onClick={() => setScript(!!i)}
                    >
                      {t(name)}
                    </button>
                  ))}
                </div>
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
                        localOnly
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
                        empty={t(
                          i === 0 ? "Choose local account" : "Use Task model",
                        )}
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
                  {t(
                    "Local evidence only · 6 runs · 24 hours · no paid inference",
                  )}
                </p>
                {error && <p role="alert">{error}</p>}
                <button
                  type="button"
                  disabled={!pin.model || !text.trim()}
                  onClick={save}
                >
                  {t("Save inactive draft")}
                </button>
              </fieldset>
            )}
          </div>
        </Dialog>
      )}
    </>
  );
}
