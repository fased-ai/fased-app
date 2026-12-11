import { createElement, Fragment, useState, type ReactNode } from "react";
import {
  parseFasedVisualSpec,
  parseSafeVisualHTML,
  type FasedVisualSpec,
  type SafeVisualNode,
  type VisualActionItem,
} from "../agent-visuals";
import { TRADE_WORKFLOW_SEED_KEY } from "./trade/strategy-workflow-templates";
import { Check, Copy } from "../icons";
import { useUI } from "../ui-preferences";

function renderSafeNode(node: SafeVisualNode, key: string): ReactNode {
  if (node.kind === "text") {
    return node.text;
  }
  const children = node.children.map((child, idx) =>
    renderSafeNode(child, `${key}-${idx}`),
  );
  if (node.tag === "br" || node.tag === "hr") {
    return createElement(node.tag, { key, ...node.attrs });
  }
  return createElement(node.tag, { key, ...node.attrs }, ...children);
}

function runVisualAction(action: VisualActionItem) {
  try {
    if (action.kind === "open_chart") {
      sessionStorage.setItem(
        "fased.trade.focus.v1",
        JSON.stringify({
          venue: action.venue,
          symbol: action.symbol,
          interval: action.interval,
        }),
      );
      window.location.hash = "#trade";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
      return;
    }
    if (action.kind === "prefill_order") {
      sessionStorage.setItem(
        "fased.trade.order.draft.v1",
        JSON.stringify({
          venue: action.venue,
          symbol: action.symbol,
          side: action.side,
          price: action.price,
          entry: action.entry,
          stop: action.stop,
          target: action.target,
          quantity: action.quantity,
        }),
      );
      window.location.hash = "#trade";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
      return;
    }
    if (action.kind === "create_task") {
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: action.taskName || action.label,
          goalDomain: "trading",
          goalObjective: action.goalObjective || action.label,
          scheduleKind: action.cronExpr ? "cron" : "interval",
          cronExpr: action.cronExpr,
          venue: action.venue || "hyperliquid",
          symbol: action.symbol || "BTC",
        }),
      );
      window.location.hash = "#tasks";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
      return;
    }
    if (action.kind === "open_strategy") {
      sessionStorage.setItem(
        TRADE_WORKFLOW_SEED_KEY,
        JSON.stringify({
          templateId: action.templateId || "wf-grid-mm",
          venue: action.venue || "hyperliquid",
          symbol: action.symbol || "BTC",
          interval: action.interval || "1h",
          requireConfirm: true,
        }),
      );
      window.location.hash = "#strategies";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
      return;
    }
    if (action.kind === "navigate" && action.route) {
      window.location.hash = `#${action.route}`;
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    }
  } catch {
    /* ignore storage failures */
  }
}

function renderStructuredSpec(
  spec: FasedVisualSpec,
  tainted = false,
): ReactNode {
  if (spec.type === "metrics") {
    return (
      <div className="cht-visual-metrics">
        {spec.items.map((item, idx) => (
          <div key={idx} className="cht-visual-metric-item">
            <span className="cht-visual-metric-label">{item.label}</span>
            <strong className="cht-visual-metric-value">{item.value}</strong>
            {item.delta && (
              <span
                className={`cht-visual-metric-delta${item.tone ? ` is-${item.tone}` : ""}`}
              >
                {item.delta}
              </span>
            )}
          </div>
        ))}
      </div>
    );
  }

  if (spec.type === "bars") {
    const maxVal = Math.max(
      1,
      ...spec.items.map((item) => Math.max(0, Math.abs(item.value))),
    );
    return (
      <div className="cht-visual-bars">
        {spec.items.map((item, idx) => {
          const pct = Math.min(
            100,
            Math.max(0, (Math.max(0, Math.abs(item.value)) / maxVal) * 100),
          );
          const formatted =
            item.displayValue ??
            `${item.value}${spec.unit ? ` ${spec.unit}` : ""}`;
          return (
            <div key={idx} className="cht-visual-bar-row">
              <div className="cht-visual-bar-meta">
                <span>{item.label}</span>
                <span className="mono">{formatted}</span>
              </div>
              <div className="cht-visual-bar-track">
                <div
                  className="cht-visual-bar-fill"
                  style={{ width: `${pct.toFixed(1)}%` }}
                />
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  if (spec.type === "table") {
    return (
      <div className="cht-visual-table-wrap">
        <table className="cht-visual-table">
          <thead>
            <tr>
              {spec.columns.map((col, idx) => (
                <th key={idx}>{col}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {spec.rows.map((row, rIdx) => (
              <tr key={rIdx}>
                {spec.columns.map((_, cIdx) => (
                  <td key={cIdx}>{row[cIdx] ?? ""}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  }

  if (spec.type === "actions") {
    if (tainted) {
      return (
        <div
          className="cht-visual-actions-row"
          data-testid="agent-action-card-suppressed"
        >
          {spec.actions.map((act, idx) => (
            <span
              key={`${act.kind}-${idx}`}
              className="cht-visual-action-btn"
              aria-disabled="true"
            >
              {act.label}
            </span>
          ))}
        </div>
      );
    }
    return (
      <div className="cht-visual-actions-row" data-testid="agent-action-card">
        {spec.actions.map((act, idx) => (
          <button
            key={`${act.kind}-${idx}`}
            type="button"
            className="cht-visual-action-btn"
            data-testid={`agent-action-btn-${act.kind}`}
            onClick={() => runVisualAction(act)}
          >
            {act.label}
          </button>
        ))}
      </div>
    );
  }

  const values = spec.values;
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = max - min || 1;
  const width = 260;
  const height = 64;
  const pad = 6;
  const points = values
    .map((v, idx) => {
      const x =
        pad + (idx / Math.max(1, values.length - 1)) * (width - pad * 2);
      const y = height - pad - ((v - min) / span) * (height - pad * 2);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
  const last = values[values.length - 1];
  const firstLabel = spec.labels?.[0] ?? "";
  const lastLabel = spec.labels?.[values.length - 1] ?? "";

  return (
    <div className="cht-visual-sparkline">
      <div className="cht-visual-spark-meta mono">
        <span>
          {min}–{max}
          {spec.unit ? ` ${spec.unit}` : ""}
        </span>
        <strong>
          {last}
          {spec.unit ? ` ${spec.unit}` : ""}
        </strong>
      </div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className="cht-visual-spark-svg"
        role="img"
        aria-label={spec.title ?? "Sparkline"}
      >
        <polyline
          className="cht-visual-spark-line"
          points={points}
          fill="none"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
      {(firstLabel || lastLabel) && (
        <div className="cht-visual-spark-labels">
          <span>{firstLabel}</span>
          <span>{lastLabel}</span>
        </div>
      )}
    </div>
  );
}

export function AgentVisualBlock({
  lang,
  code,
  defaultView = "preview",
  tainted = false,
}: {
  lang: string;
  code: string;
  defaultView?: "preview" | "code";
  tainted?: boolean;
}) {
  const { t } = useUI();
  const [view, setView] = useState<"preview" | "code">(defaultView);
  const [copied, setCopied] = useState(false);

  const normalizedLang = lang.trim().toLowerCase();
  const visualSpec =
    normalizedLang === "fased-visual" ? parseFasedVisualSpec(code) : null;
  const safeNodes =
    normalizedLang === "fased-visual" ? [] : parseSafeVisualHTML(code);
  const canPreview = visualSpec !== null || safeNodes.length > 0;
  const effectiveView = canPreview ? view : "code";

  const title =
    visualSpec?.title ??
    (normalizedLang === "fased-visual"
      ? "Visual"
      : normalizedLang || "Preview");

  return (
    <div className="cht-visual-card">
      <div className="cht-visual-head">
        <strong className="cht-visual-title">{title}</strong>
        <div className="cht-visual-actions">
          {canPreview && (
            <div className="cht-visual-tabs" role="group">
              <button
                type="button"
                aria-pressed={effectiveView === "preview"}
                onClick={() => setView("preview")}
              >
                {t("Preview")}
              </button>
              <button
                type="button"
                aria-pressed={effectiveView === "code"}
                onClick={() => setView("code")}
              >
                {t("Source")}
              </button>
            </div>
          )}
          <button
            type="button"
            className="cht-code-copy"
            onClick={() => {
              void navigator.clipboard?.writeText(code);
              setCopied(true);
              setTimeout(() => setCopied(false), 1200);
            }}
          >
            {copied ? <Check size={12} /> : <Copy size={12} />}
            <span>{copied ? t("Copied") : t("Copy")}</span>
          </button>
        </div>
      </div>

      {effectiveView === "preview" && canPreview ? (
        <div className="cht-visual-body">
          {visualSpec ? (
            renderStructuredSpec(visualSpec, tainted)
          ) : (
            <div className="cht-visual-html">
              {createElement(
                Fragment,
                null,
                ...safeNodes.map((node, idx) =>
                  renderSafeNode(node, `n${idx}`),
                ),
              )}
            </div>
          )}
        </div>
      ) : (
        <pre className="cht-code-pre">
          <code>{code}</code>
        </pre>
      )}
    </div>
  );
}
