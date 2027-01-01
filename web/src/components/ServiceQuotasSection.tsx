import { useCallback, useEffect, useState } from "react";
import { Globe2, Pause, Play, Shield } from "../icons";
import { useWorkspace } from "../workspace";
import {
  listServiceQuotas,
  upsertServiceQuota,
  type CoreRequestOnly,
  type ServiceQuotaRule,
} from "../wallets";

const OPTIONAL_KEYED_QUOTA_IDS = new Set([
  "birdeye",
  "coingecko_pro",
  "mobula",
  "goplus",
  "finnhub",
  "tradingeconomics",
  "cryptopanic",
  "marketaux",
  "fmp",
  "twelvedata",
  "massive",
]);

const usd = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  maximumFractionDigits: 6,
});

export function quotaUSD(amount: number) {
  return usd.format(amount);
}

export function providerHoldNote(
  q: Pick<
    ServiceQuotaRule,
    | "heldRequestsMonth"
    | "heldMonthMicroUsd"
    | "heldTodayMicroUsd"
    | "pricedHoldsMonth"
    | "maxDailyUsd"
    | "maxMonthlyUsd"
  >,
  t: (key: string) => string,
) {
  if (!q.heldRequestsMonth) return "";
  const count = t("Unconfirmed requests this month ({count}).").replace(
    "{count}",
    String(q.heldRequestsMonth),
  );
  const amount = q.heldMonthMicroUsd
    ? t("Usage includes {day} reserved today and {month} this month.")
        .replace("{day}", quotaUSD((q.heldTodayMicroUsd ?? 0) / 1e6))
        .replace("{month}", quotaUSD(q.heldMonthMicroUsd / 1e6))
    : "";
  const priced =
    q.pricedHoldsMonth ??
    (q.heldRequestsMonth === 1 && q.heldMonthMicroUsd ? 1 : 0);
  const blocked =
    ((q.maxDailyUsd ?? 0) > 0 || (q.maxMonthlyUsd ?? 0) > 0) &&
    priced < q.heldRequestsMonth;
  return [
    count,
    amount,
    blocked &&
      t(
        "The USD cap blocks new requests because an earlier request has no verified cost limit.",
      ),
    t("Check provider billing before retrying."),
  ]
    .filter(Boolean)
    .join(" ");
}

function quotaUnitMeta(
  q: ServiceQuotaRule,
  t: (key: string) => string,
): { unitLabel: string; budgetLabel: string } {
  const u =
    q.unit ??
    (q.category === "ai_provider"
      ? "usd"
      : q.serviceId === "helius"
        ? "credits"
        : q.serviceId === "birdeye"
          ? "cu"
          : "requests");
  if (u === "credits") {
    return {
      unitLabel: t("credits"),
      budgetLabel: t("Daily credit budget"),
    };
  }
  if (u === "cu") {
    return {
      unitLabel: "CU",
      budgetLabel: t("Daily CU budget"),
    };
  }
  return {
    unitLabel: t("requests"),
    budgetLabel: t("Daily request limit"),
  };
}

export function ServiceQuotasSection({
  core,
  category,
  serviceIds,
  configuredPluginIds,
  compact = false,
  t,
}: {
  core: CoreRequestOnly;
  category: "ai_provider" | "data_api";
  serviceIds?: string[];
  configuredPluginIds?: Set<string>;
  compact?: boolean;
  t: (key: string) => string;
}) {
  const { pushNotification } = useWorkspace();
  const [loadFailed, setLoadFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [quotas, setQuotas] = useState<ServiceQuotaRule[]>([]);
  const [editingId, setEditingId] = useState("");
  const [draft, setDraft] = useState<Partial<ServiceQuotaRule>>({});
  const [busy, setBusy] = useState(false);
  const setError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "system",
        tone: "error",
        styleOverride: "toast",
        sound: "error",
        title: clean,
        dedupeKey: `quota-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );

  useEffect(() => {
    let cancelled = false;
    setLoadFailed(false);
    setQuotas([]);
    setEditingId("");
    void listServiceQuotas(core)
      .then((res) => {
        if (!cancelled) {
          setQuotas(
            res.quotas.filter((q) => {
              if (q.category !== category) return false;
              if (serviceIds && !serviceIds.includes(q.serviceId)) return false;
              if (
                configuredPluginIds &&
                OPTIONAL_KEYED_QUOTA_IDS.has(q.serviceId) &&
                !configuredPluginIds.has(q.serviceId) &&
                q.creditsToday === 0 &&
                q.requestsToday === 0 &&
                (q.dailyCreditBudget ?? 0) === 0 &&
                (q.maxRequestsPerMin ?? 0) === 0 &&
                !q.paused
              ) {
                return false;
              }
              return true;
            }),
          );
        }
      })
      .catch(() => {
        if (!cancelled) setLoadFailed(true);
      });
    return () => {
      cancelled = true;
    };
  }, [
    core,
    retry,
    category,
    serviceIds?.join(","),
    configuredPluginIds ? [...configuredPluginIds].sort().join(",") : "",
  ]);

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

  if (loadFailed)
    return (
      <div role="alert" className="wt-wmeta-note">
        {t("Quota and billing data unavailable.")}{" "}
        <button
          type="button"
          className="secondary"
          onClick={() => setRetry((n) => n + 1)}
        >
          {t("Retry")}
        </button>
      </div>
    );
  if (quotas.length === 0) return null;

  return (
    <section
      className={
        compact
          ? "wt-quota-section is-compact"
          : "settings-modal-card wt-quota-section"
      }
    >
      {!compact && (
        <div className="wt-quota-head">
          <h3>
            <Shield size={14} aria-hidden="true" />
            <span>{t("API Quotas & Spend Limits")}</span>
          </h3>
        </div>
      )}
      <div className="wt-quota-list">
        {quotas.map((q) => {
          const isEdit = editingId === q.serviceId;
          const holdNote =
            category === "ai_provider" ? providerHoldNote(q, t) : "";
          const pct =
            q.maxDailyUsd && q.maxDailyUsd > 0
              ? Math.min(100, (q.spentTodayUsd / q.maxDailyUsd) * 100)
              : q.dailyCreditBudget && q.dailyCreditBudget > 0
                ? Math.min(100, (q.creditsToday / q.dailyCreditBudget) * 100)
                : 0;
          const hourly = q.hourlyCredits ?? [];
          const maxHourly = Math.max(1, ...hourly);
          const hasHourly = hourly.some((n) => n > 0);
          const sourceEntries = Object.entries(q.bySource ?? {}).filter(
            ([, v]) => v > 0,
          );
          const { unitLabel, budgetLabel } = quotaUnitMeta(q, t);
          const countVal =
            q.unit === "requests" && q.requestsToday > 0 && q.creditsToday === 0
              ? q.requestsToday
              : q.creditsToday;
          return (
            <div key={q.serviceId} className="wt-quota-row">
              <div className="wt-quota-row-top">
                <div className="wt-quota-title">
                  <strong>{q.label}</strong>
                  {q.freePublic && <span className="f-pill">{t("Free")}</span>}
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
                      ? `${quotaUSD(q.spentTodayUsd)} / ${q.maxDailyUsd && q.maxDailyUsd > 0 ? quotaUSD(q.maxDailyUsd) : t("Unlimited")} ${t("day")}`
                      : q.dailyCreditBudget && q.dailyCreditBudget > 0
                        ? `${countVal.toLocaleString()} / ${q.dailyCreditBudget.toLocaleString()} ${unitLabel}`
                        : `${countVal.toLocaleString()} ${unitLabel} · ${t("Unlimited")}`}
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
              {holdNote && (
                <div className="wt-wmeta-note" role="status">
                  {holdNote}
                </div>
              )}
              {((q.dailyCreditBudget ?? 0) > 0 || (q.maxDailyUsd ?? 0) > 0) && (
                <div className="wt-wusage-track" aria-hidden="true">
                  <div
                    className="wt-wusage-fill"
                    style={{ width: `${pct}%` }}
                  />
                </div>
              )}
              {(() => {
                const hostEntries = Object.entries(q.byHost ?? {}).filter(
                  ([, v]) => v > 0,
                );
                if (
                  !hasHourly &&
                  sourceEntries.length === 0 &&
                  hostEntries.length === 0
                ) {
                  return null;
                }
                return (
                  <div className="wt-quota-telemetry">
                    {hasHourly && (
                      <div
                        className="wt-quota-bars"
                        aria-label={t("24h usage")}
                      >
                        {hourly.map((val, hr) => (
                          <i
                            key={hr}
                            title={`${String(hr).padStart(2, "0")}:00 UTC · ${val.toLocaleString()} ${unitLabel}`}
                            style={{
                              height: `${Math.max(val > 0 ? 18 : 6, Math.round((val / maxHourly) * 100))}%`,
                              opacity: val > 0 ? 1 : 0.25,
                            }}
                          />
                        ))}
                      </div>
                    )}
                    {(sourceEntries.length > 0 || hostEntries.length > 0) && (
                      <div className="wt-quota-sources f-mono">
                        {sourceEntries.map(([src, cnt]) => (
                          <span key={src} className="f-pill">
                            {`${src} ${cnt.toLocaleString()}`}
                          </span>
                        ))}
                        {hostEntries.map(([host, cnt]) => (
                          <span key={`host:${host}`} className="f-pill">
                            <Globe2 size={11} aria-hidden="true" />
                            <span>{`${host} · ${cnt.toLocaleString()}`}</span>
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                );
              })()}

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
                        <span>{budgetLabel}</span>
                        <input
                          type="number"
                          min="0"
                          step={q.unit === "credits" ? "10000" : "100"}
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
