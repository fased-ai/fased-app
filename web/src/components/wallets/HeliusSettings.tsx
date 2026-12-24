import {
  createContext,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  Activity,
  CircleHelp,
  Plus,
  RefreshCw,
  Settings2,
  Trash2,
} from "../../icons";
import { Dialog } from "../shared";
import {
  requestHeliusUsage,
  type HeliusChange,
  type CoreRequestOnly,
  type HeliusUsageReport,
} from "../../wallets";
import type { RunWithStepUpFn } from "./useWalletActions";

// Both surfaces can be open. Keep reports in this workspace and drafts in each editor.
function useReports() {
  const [report, publish] = useState<HeliusUsageReport>();
  const revision = useRef(0);
  return { report, publish, revision };
}
const Reports = createContext<ReturnType<typeof useReports> | null>(null);
export function HeliusProvider({ children }: { children: ReactNode }) {
  return <Reports.Provider value={useReports()}>{children}</Reports.Provider>;
}

export function HeliusSettings({
  core,
  runWithStepUp,
  inline,
  busy,
  t,
  onRefresh,
}: {
  core: CoreRequestOnly;
  runWithStepUp: RunWithStepUpFn;
  inline?: boolean;
  busy: boolean;
  t: (s: string) => string;
  onRefresh?: () => void;
}) {
  const { report: heliusUsage, publish, revision } = useContext(Reports)!;
  const heliusProjects = heliusUsage?.projects ?? [];
  const [open, setOpen] = useState(false);
  const [heliusLabel, setHeliusLabel] = useState("");
  const [heliusProjectId, setHeliusProjectId] = useState("");
  const [heliusApiKey, setHeliusApiKey] = useState("");
  const [heliusLowPct, setHeliusLowPct] = useState("20");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const prefix = inline ? "rpc-helius-" : "helius-";
  const request = core.request;
  const lifetime = useRef(0);
  const disabled = busy || saving;
  async function refresh() {
    const ticket = ++revision.current,
      mount = lifetime.current;
    setLoading(true);
    setMessage("");
    setError("");
    try {
      const next = await requestHeliusUsage({ request });
      if (mount === lifetime.current && ticket === revision.current)
        publish(next);
    } catch {
      if (mount === lifetime.current && ticket === revision.current)
        setError(t("Could not refresh Helius usage"));
    } finally {
      if (mount === lifetime.current) setLoading(false);
    }
  }
  useEffect(() => {
    void refresh();
    return () => {
      lifetime.current++;
    };
  }, [request]);

  async function change(input: HeliusChange) {
    const mount = lifetime.current;
    const affected =
      input.action === "upsert"
        ? [
            [
              input.label,
              input.projectId.length > 8
                ? input.projectId.slice(0, 4) + "…" + input.projectId.slice(-4)
                : "****",
              input.lowCreditPct + "%",
            ]
              .filter(Boolean)
              .join(" · "),
          ]
        : heliusProjects
            .filter((p) => input.action === "clear" || input.id === p.id)
            .map((p) => p.label + " · " + (p.projectIdMasked || p.id));
    const label =
      input.action === "upsert"
        ? "Save Helius project"
        : input.action === "clear"
          ? "Disconnect all Helius projects"
          : "Remove Helius project";
    setMessage("");
    setError("");
    try {
      await runWithStepUp(
        "rpc",
        "helius-usage",
        async (token) => {
          if (mount !== lifetime.current) return;
          setSaving(true);
          const ticket = ++revision.current;
          try {
            const next = await requestHeliusUsage({ request }, input, token);
            if (mount !== lifetime.current) return;
            if (ticket !== revision.current) return;
            if (input.action !== "delete") {
              setHeliusApiKey("");
              setHeliusProjectId("");
              setHeliusLabel("");
              setHeliusLowPct("20");
            }
            publish(next);
            setMessage(t("Helius changes saved"));
            if (input.action === "clear") setOpen(false);
          } finally {
            if (mount === lifetime.current) setSaving(false);
          }
        },
        undefined,
        undefined,
        affected.map((value, i) => ({
          label:
            affected.length > 1
              ? t(label) + " " + (i + 1) + "/" + affected.length
              : t(label),
          value,
        })),
      );
    } catch (err) {
      if (mount === lifetime.current)
        setError(
          err instanceof Error
            ? err.message
            : t("Could not save Helius credentials"),
        );
    }
  }
  const status = (
    <>
      {message && <div role="status">{message}</div>}
      {(error || heliusUsage?.error) && (
        <div className="wt-notice-err" role="alert">
          {error || heliusUsage?.error}
        </div>
      )}
    </>
  );
  const editor = (
    <div className="wt-form-stack">
      {status}
      <div className="wt-field-help-head">
        <span className="wt-field-hint">
          {t(
            "Dashboard -> select project -> copy Project ID from Project Settings or URL (/projects/<id>), then copy your regular Helius API key from API Keys.",
          )}
        </span>
        <span
          className="wt-help-tip"
          data-tooltip={t(
            "Helius requires the API key to belong to the exact Project ID entered. Add as many Helius projects as you want to monitor credits left and trigger low-credit alerts.",
          )}
        >
          <CircleHelp size={13} aria-hidden="true" />
        </span>
      </div>

      {heliusProjects.length > 0 && (
        <div className="wt-helius-modal-list">
          {heliusProjects.map((p) => (
            <div key={p.id} className="wt-helius-modal-item">
              <div>
                <strong>{p.label}</strong>
                <div className="f-mono wt-wmeta-note">
                  {p.projectIdMasked || p.id} ·{" "}
                  {p.error ||
                    p.creditsRemaining.toLocaleString() +
                      " " +
                      t("credits left")}
                </div>
              </div>
              <button
                type="button"
                className="f-icon-btn"
                disabled={disabled}
                aria-label={t("Remove") + " " + p.label}
                onClick={() => void change({ action: "delete", id: p.id })}
              >
                <Trash2 size={13} />
              </button>
            </div>
          ))}
        </div>
      )}
      <form
        className="wt-form-stack"
        onSubmit={(e) => {
          e.preventDefault();
          if (disabled) return;
          void change({
            action: "upsert",
            label: heliusLabel.trim(),
            projectId: heliusProjectId.trim(),
            apiKey: heliusApiKey.trim(),
            lowCreditPct: Number(heliusLowPct) || 20,
          });
        }}
      >
        <div className="wt-wform-row2">
          <div className="wt-field">
            <label htmlFor={prefix + "proj-label"}>
              {t("Label (optional)")}
            </label>
            <input
              disabled={disabled}
              id={prefix + "proj-label"}
              type="text"
              placeholder="Mainnet Node"
              value={heliusLabel}
              onChange={(e) => setHeliusLabel(e.target.value)}
            />
          </div>
          <div className="wt-field">
            <label htmlFor={prefix + "low-pct"}>
              {t("Low-credit alert (%)")}
            </label>
            <input
              disabled={disabled}
              id={prefix + "low-pct"}
              type="number"
              min={1}
              max={90}
              value={heliusLowPct}
              onChange={(e) => setHeliusLowPct(e.target.value)}
            />
          </div>
        </div>
        <div className="wt-field">
          <label htmlFor={prefix + "project-id"}>
            {t("Helius Project ID")}
          </label>
          <input
            disabled={disabled}
            id={prefix + "project-id"}
            type="text"
            placeholder={t("Paste Project ID from Helius Project Settings")}
            value={heliusProjectId}
            onChange={(e) => setHeliusProjectId(e.target.value)}
          />
        </div>
        <div className="wt-field">
          <label htmlFor={prefix + "api-key"}>{t("Helius API key")}</label>
          <input
            disabled={disabled}
            id={prefix + "api-key"}
            type="password"
            autoComplete="off"
            placeholder={t("Paste regular Helius API key…")}
            value={heliusApiKey}
            onChange={(e) => setHeliusApiKey(e.target.value)}
          />
        </div>
        <div className="wt-dialog-actions">
          {heliusProjects.length > 0 && (
            <button
              type="button"
              className="wt-btn-soft"
              disabled={disabled}
              onClick={() => void change({ action: "clear" })}
            >
              {t(inline ? "Disconnect" : "Clear all")}
            </button>
          )}
          <button
            type="submit"
            className="wt-btn-rose-sm"
            disabled={
              disabled || !heliusProjectId.trim() || !heliusApiKey.trim()
            }
          >
            {t(inline ? "Connect Helius Billing" : "Add Helius Project")}
          </button>
        </div>
      </form>
    </div>
  );
  const refreshButton = (
    <button
      type="button"
      className="wt-btn-soft"
      disabled={disabled || loading}
      onClick={() => {
        void refresh();
        onRefresh?.();
      }}
    >
      <RefreshCw size={13} className={loading ? "is-spin" : undefined} />
      {t("Refresh")}
    </button>
  );
  if (inline)
    return (
      <div className="wt-form-stack wt-wadv-body">
        {heliusUsage?.configured && (
          <div className="wt-review-box">
            {heliusUsage.plan && (
              <div>
                {t("Plan")} · {heliusUsage.plan}
              </div>
            )}
            {!!heliusUsage.creditsLimit && (
              <div>
                {t("Credits")} ·{" "}
                {(heliusUsage.creditsUsed ?? 0).toLocaleString()} /{" "}
                {heliusUsage.creditsLimit.toLocaleString()}
              </div>
            )}
            {heliusUsage.cycleStart && heliusUsage.cycleEnd && (
              <div>
                {t("Cycle")} · {heliusUsage.cycleStart} → {heliusUsage.cycleEnd}
              </div>
            )}
          </div>
        )}
        {refreshButton}
        {editor}
      </div>
    );
  return (
    <>
      <div className="wt-helius-sync-bar">
        <div className="wt-helius-sync-left">
          <Activity size={14} />
          <h3>{t("Solana RPC")}</h3>
          {heliusUsage && !heliusUsage.configured && !heliusUsage.error && (
            <span className="f-pill">{t("Public / Custom")}</span>
          )}
          {heliusUsage?.lowAlert && (
            <span className="wt-notice-warn">
              {t("Low Helius credits")} {heliusUsage.pctRemaining ?? 0}%
            </span>
          )}
        </div>
        <div className="wt-helius-sync-actions">
          {refreshButton}
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() => setOpen(true)}
          >
            <Plus size={13} />
            {t("Helius")}
          </button>
          {heliusUsage?.configured && (
            <button
              type="button"
              className="wt-btn-soft"
              onClick={() => setOpen(true)}
            >
              <Settings2 size={13} />
              {t("Manage")}
            </button>
          )}
        </div>
      </div>
      {open ? (
        <Dialog title={t("Helius RPC Projects")} onClose={() => setOpen(false)}>
          {editor}
        </Dialog>
      ) : (
        status
      )}
      {heliusUsage?.configured && heliusProjects.length > 0 && (
        <div className="wt-helius-project-list">
          {heliusProjects.map((p) => {
            const remPct =
              p.pctRemaining ??
              (p.creditsLimit && p.creditsLimit > 0
                ? Math.round((p.creditsRemaining / p.creditsLimit) * 1000) / 10
                : 0);
            return (
              <div key={p.id} className="wt-helius-project-line">
                <div className="wt-helius-project-title">
                  <strong>{p.label}</strong>
                  <span className="f-pill f-mono">
                    {p.projectIdMasked || p.id}
                  </span>
                  {p.plan && <span className="f-pill">{p.plan}</span>}
                  {p.lowAlert && (
                    <span className="wt-notice-warn">
                      {`${t("Low credits")} <= ${p.lowCreditPct ?? 20}%`}
                    </span>
                  )}
                </div>
                <div className="wt-helius-project-stats">
                  <span className="f-mono wt-helius-credits-left">
                    {p.error
                      ? p.error
                      : `${p.creditsRemaining.toLocaleString()} ${t("credits left")}${p.creditsLimit ? ` · ${remPct}% (${p.creditsUsed.toLocaleString()} / ${p.creditsLimit.toLocaleString()})` : ""}`}
                  </span>
                  {!p.error && (p.creditsLimit ?? 0) > 0 && (
                    <div className="wt-wusage-bar wt-helius-bar-inline">
                      <div
                        className={`wt-wusage-fill${p.lowAlert ? " is-low" : ""}`}
                        style={{
                          width: `${Math.max(2, Math.min(100, remPct))}%`,
                        }}
                      />
                    </div>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
