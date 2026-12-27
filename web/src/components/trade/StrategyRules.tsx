import { useState } from "react";
import { useUI } from "../../ui-preferences";
import { readRule, ruleSource, type CrossRule } from "./strategy-rules";

export function StrategyRules({
  source,
  onChange,
  children,
}: {
  source: string;
  onChange: (source: string) => void;
  children: React.ReactNode;
}) {
  const { t } = useUI();
  const [mode, setMode] = useState<"Guided" | "Visual" | "Script">("Script");
  const rule = readRule(source);
  const selected = rule ? mode : "Script";
  function update(change: Partial<CrossRule>) {
    if (rule) onChange(ruleSource({ ...rule, ...change }));
  }
  function field(
    key: "fast" | "slow" | "stop",
    label: string,
    min: number,
    max: number,
    step = 1,
  ) {
    if (!rule) return null;
    return (
      <label className="wt-field">
        {t(label)}
        <input
          type="number"
          min={min}
          max={max}
          step={step}
          key={rule[key]}
          defaultValue={rule[key]}
          onBlur={(e) => {
            if (!e.currentTarget.validity.valid || !e.currentTarget.value) {
              e.currentTarget.value = String(rule[key]);
              return;
            }
            update({ [key]: e.currentTarget.valueAsNumber });
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") e.currentTarget.blur();
          }}
        />
      </label>
    );
  }
  return (
    <>
      <div className="trd-inline-actions">
        {(["Script", "Guided", "Visual"] as const).map((m) => (
          <button
            type="button"
            key={m}
            className={"trade-mini-btn" + (selected === m ? " is-active" : "")}
            aria-pressed={selected === m}
            disabled={!rule && m !== "Script"}
            title={
              !rule && m !== "Script"
                ? t("Custom script · edit source")
                : undefined
            }
            onClick={() => setMode(m)}
          >
            {t(m)}
          </button>
        ))}
      </div>
      {selected === "Script" || !rule ? (
        children
      ) : (
        <div className="wt-stack">
          <div className="trd-inline-actions">
            {(["long", "short"] as const).map((side) => (
              <button
                type="button"
                key={side}
                className={
                  "trade-mini-btn" + (side === rule.side ? " is-active" : "")
                }
                aria-pressed={side === rule.side}
                onClick={() => update({ side })}
              >
                {t(side === "long" ? "Long" : "Short")}
              </button>
            ))}
          </div>
          <div className="trd-inline-actions">
            {field("fast", "Fast EMA", 1, rule.slow - 1)}
            {selected === "Visual" && (
              <strong>{rule.side === "long" ? "↗" : "↘"}</strong>
            )}
            {field("slow", "Slow EMA", rule.fast + 1, 500)}
            {selected === "Visual" && (
              <strong>→ {t(rule.side === "long" ? "Long" : "Short")} →</strong>
            )}
            {field("stop", "Stop %", 0.1, 100, 0.1)}
          </div>
          {selected === "Visual" && (
            <output className="mono">
              EMA {rule.fast} {rule.side === "long" ? "↘" : "↗"} EMA {rule.slow}{" "}
              → {t("Exit")}
            </output>
          )}
        </div>
      )}
    </>
  );
}
