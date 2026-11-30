import { useEffect, useState } from "react";
import { Pause, Play, Shield } from "../icons";
import {
  listServiceQuotas,
  upsertServiceQuota,
  type CoreRequestOnly,
  type ServiceQuotaRule,
} from "../wallets";

export function ServiceQuotasSection({
  core,
  category,
  t,
}: {
  core: CoreRequestOnly;
  category: "ai_provider" | "data_api";
  t: (key: string) => string;
}) {
  const [quotas, setQuotas] = useState<ServiceQuotaRule[]>([]);
  const [editingId, setEditingId] = useState("");
  const [draft, setDraft] = useState<Partial<ServiceQuotaRule>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    void listServiceQuotas(core)
      .then((res) => {
        if (!cancelled) {
          setQuotas(res.quotas.filter((q) => q.category === category));
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [core, category]);

  async function saveRule(rule: ServiceQuotaRule) {
    setBusy(true);
    setError("");
    try {
      const res = await upsertServiceQuota(core, rule);
      setQuotas((prev) =>
        prev.map((q) => (q.serviceId === res.quota.serviceId ? res.quota : q)),
      );
      setEditingId("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save quota");
    } finally {
      setBusy(false);
    }
  }

  if (quotas.length === 0) return null;

  return (
    <section className="settings-modal-card wt-quota-section">
      <div className="wt-quota-head">
        <h3>
          <Shield size={14} aria-hidden="true" />
          <span>{t("API Quotas & Spend Limits")}</span>
        </h3>
      </div>
      {error && <div className="wt-notice-err">{error}</div>}
      <div className="wt-quota-list">
        {quotas.map((q) => {
          const isEdit = editingId === q.serviceId;
          const pct =
            q.maxDailyUsd && q.maxDailyUsd > 0
              ? Math.min(100, (q.spentTodayUsd / q.maxDailyUsd) * 100)
              : q.dailyCreditBudget && q.dailyCreditBudget > 0
                ? Math.min(100, (q.creditsToday / q.dailyCreditBudget) * 100)
                : 0;
          return (
            <div key={q.serviceId} className="wt-quota-row">
              <div className="wt-quota-row-top">
                <div className="wt-quota-title">
                  <strong>{q.label}</strong>
                  {q.paused && (
                    <span className="f-pill is-danger">{t("Paused")}</span>
                  )}
                  {q.warning80Pct && !q.paused && (
                    <span className="f-pill is-warn">80%+</span>
                  )}
                  {q.failoverService && (
                    <span className="f-pill">{`→ ${q.failoverService}`}</span>
                  )}
                </div>
                <div className="wt-quota-actions">
                  <span className="f-mono wt-wmeta-note">
                    {category === "ai_provider"
                      ? `$${q.spentTodayUsd.toFixed(2)} / $${(q.maxDailyUsd ?? 0).toFixed(0)} ${t("day")}`
                      : `${q.creditsToday.toLocaleString()} / ${(q.dailyCreditBudget ?? 0).toLocaleString()} ${t("credits")}`}
                  </span>
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={q.paused ? t("Resume") : t("Pause")}
                    disabled={busy}
                    onClick={() => void saveRule({ ...q, paused: !q.paused })}
                  >
                    {q.paused ? (
                      <Play size={12} aria-hidden="true" />
                    ) : (
                      <Pause size={12} aria-hidden="true" />
                    )}
                  </button>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => {
                      if (isEdit) {
                        setEditingId("");
                      } else {
                        setEditingId(q.serviceId);
                        setDraft(q);
                      }
                    }}
                  >
                    {isEdit ? t("Cancel") : t("Limits")}
                  </button>
                </div>
              </div>
              <div className="wt-wusage-track" aria-hidden="true">
                <div className="wt-wusage-fill" style={{ width: `${pct}%` }} />
              </div>

              {isEdit && (
                <div className="wt-quota-edit">
                  {category === "ai_provider" ? (
                    <div className="wt-wform-row2">
                      <label className="wt-field">
                        <span>{t("Daily cap (USD)")}</span>
                        <input
                          type="number"
                          min="0"
                          step="1"
                          value={draft.maxDailyUsd ?? 0}
                          onChange={(e) =>
                            setDraft((d) => ({
                              ...d,
                              maxDailyUsd: Number(e.target.value),
                            }))
                          }
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Monthly cap (USD)")}</span>
                        <input
                          type="number"
                          min="0"
                          step="5"
                          value={draft.maxMonthlyUsd ?? 0}
                          onChange={(e) =>
                            setDraft((d) => ({
                              ...d,
                              maxMonthlyUsd: Number(e.target.value),
                            }))
                          }
                        />
                      </label>
                    </div>
                  ) : (
                    <div className="wt-wform-row2">
                      <label className="wt-field">
                        <span>{t("Daily credit budget")}</span>
                        <input
                          type="number"
                          min="0"
                          step="10000"
                          value={draft.dailyCreditBudget ?? 0}
                          onChange={(e) =>
                            setDraft((d) => ({
                              ...d,
                              dailyCreditBudget: Number(e.target.value),
                            }))
                          }
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Max requests / min")}</span>
                        <input
                          type="number"
                          min="0"
                          step="10"
                          value={draft.maxRequestsPerMin ?? 0}
                          onChange={(e) =>
                            setDraft((d) => ({
                              ...d,
                              maxRequestsPerMin: Number(e.target.value),
                            }))
                          }
                        />
                      </label>
                    </div>
                  )}
                  <div className="wt-wform-row2">
                    <label className="wt-field">
                      <span>{t("Failover service")}</span>
                      <input
                        value={draft.failoverService ?? ""}
                        onChange={(e) =>
                          setDraft((d) => ({
                            ...d,
                            failoverService: e.target.value,
                          }))
                        }
                        placeholder="anthropic"
                      />
                    </label>
                    <label className="wt-toggle-row">
                      <span>{t("Fail closed at cap")}</span>
                      <input
                        type="checkbox"
                        checked={Boolean(draft.failClosed)}
                        onChange={(e) =>
                          setDraft((d) => ({
                            ...d,
                            failClosed: e.target.checked,
                          }))
                        }
                      />
                    </label>
                  </div>
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    disabled={busy}
                    onClick={() => void saveRule({ ...q, ...draft })}
                  >
                    {t("Save limits")}
                  </button>
                </div>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}
