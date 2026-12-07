import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Activity, Pause, Play, RefreshCw, Shield } from "../../icons";
import {
  fetchHeliusAdminUsage,
  listServiceQuotas,
  saveHeliusAdminCredentials,
  upsertServiceQuota,
  type CoreRequestOnly,
  type HeliusUsageReport,
  type ServiceQuotaRule,
} from "../../wallets";
import { ServiceQuotasSection } from "../ServiceQuotasSection";

const ENGINE_DEFS = [
  { key: "mine", label: "Mining" },
  { key: "wallets", label: "Wallets & Stats" },
  { key: "trade", label: "Trading" },
  { key: "watch", label: "Watchlist" },
  { key: "osint", label: "Investigate" },
] as const;

export function WalletUsageApisPanel({
  core,
  runWithStepUp,
  t,
}: {
  core: CoreRequestOnly;
  runWithStepUp?: (
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
  ) => Promise<boolean | void>;
  t: (key: string) => string;
}) {
  const [heliusUsage, setHeliusUsage] = useState<HeliusUsageReport | null>(
    null,
  );
  const [heliusProjectId, setHeliusProjectId] = useState("");
  const [heliusAdminKey, setHeliusAdminKey] = useState("");
  const [heliusLoading, setHeliusLoading] = useState(false);

  const [heliusQuota, setHeliusQuota] = useState<ServiceQuotaRule | null>(null);
  const [engineCaps, setEngineCaps] = useState<Record<string, string>>({});

  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    setHeliusLoading(true);
    try {
      const [hRes, qRes] = await Promise.allSettled([
        fetchHeliusAdminUsage(core),
        listServiceQuotas(core),
      ]);
      if (hRes.status === "fulfilled") setHeliusUsage(hRes.value);
      if (qRes.status === "fulfilled") {
        const hel =
          (qRes.value.quotas ?? []).find((q) => q.serviceId === "helius") ??
          null;
        setHeliusQuota(hel);
        const caps: Record<string, string> = {};
        for (const def of ENGINE_DEFS) {
          const val = hel?.engineLimits?.[def.key];
          caps[def.key] = val && val > 0 ? String(val) : "";
        }
        setEngineCaps(caps);
      }
    } finally {
      setHeliusLoading(false);
    }
  }, [core]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  async function handleSaveHeliusAdmin(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    const pid = heliusProjectId.trim();
    const key = heliusAdminKey.trim();
    const run = async (stepUpToken?: string) => {
      const next = await saveHeliusAdminCredentials(
        core,
        pid,
        key,
        stepUpToken,
      );
      setHeliusUsage(next);
      setHeliusProjectId("");
      setHeliusAdminKey("");
      setNotice(
        next.configured
          ? t("Helius billing sync saved")
          : t("Helius billing credentials cleared"),
      );
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp("rpc", "helius-usage", run);
      } else {
        await run();
      }
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Could not save Helius credentials"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveEnginePolicies(
    nextLimits: Record<string, number>,
    nextPaused: string[],
  ) {
    if (!heliusQuota) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await upsertServiceQuota(core, {
        ...heliusQuota,
        engineLimits: nextLimits,
        pausedEngines: nextPaused,
      });
      setHeliusQuota(res.quota);
      setNotice(t("Engine RPC quota updated"));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not update engine quota"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleEnginePause(engineKey: string) {
    if (!heliusQuota) return;
    const pausedSet = new Set(heliusQuota.pausedEngines ?? []);
    if (pausedSet.has(engineKey)) {
      pausedSet.delete(engineKey);
    } else {
      pausedSet.add(engineKey);
    }
    const nextLimits: Record<string, number> = {};
    for (const def of ENGINE_DEFS) {
      const raw = Number(engineCaps[def.key] || "0");
      if (Number.isFinite(raw) && raw > 0) {
        nextLimits[def.key] = Math.floor(raw);
      }
    }
    await handleSaveEnginePolicies(nextLimits, Array.from(pausedSet));
  }

  async function handleSaveAllEngineCaps() {
    if (!heliusQuota) return;
    const nextLimits: Record<string, number> = {};
    for (const def of ENGINE_DEFS) {
      const raw = Number(engineCaps[def.key] || "0");
      if (Number.isFinite(raw) && raw > 0) {
        nextLimits[def.key] = Math.floor(raw);
      }
    }
    await handleSaveEnginePolicies(nextLimits, heliusQuota.pausedEngines ?? []);
  }

  const heliusPct =
    heliusUsage?.creditsLimit && heliusUsage.creditsLimit > 0
      ? ((heliusUsage.creditsUsed ?? 0) / heliusUsage.creditsLimit) * 100
      : 0;
  const heliusLowWarn = heliusUsage?.configured && heliusPct >= 80;

  return (
    <section className="wt-wmain wt-usage-grid" aria-label={t("Usage & APIs")}>
      {error && (
        <div className="wt-notice-err" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="wt-notice-ok" role="status">
          {notice}
        </div>
      )}

      <div className="wt-usage-cards">
        <div className="wt-wcard">
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Activity size={14} aria-hidden="true" />
              <h3>{t("Helius Billing & Credits Sync")}</h3>
            </div>
            <button
              type="button"
              className="f-icon-btn"
              disabled={heliusLoading || busy}
              data-tooltip={t("Refresh")}
              aria-label={t("Refresh Helius usage")}
              onClick={() => void loadAll()}
            >
              <RefreshCw
                size={13}
                className={heliusLoading ? "is-spin" : undefined}
                aria-hidden="true"
              />
            </button>
          </div>

          {heliusLowWarn && (
            <div className="wt-notice-warn">
              {t("Helius cycle credits reached 80%+ usage")}
            </div>
          )}

          {heliusUsage?.configured ? (
            <div className="wt-kv-rows">
              <div className="wt-kv-row">
                <span>{t("Plan")}</span>
                <strong>{heliusUsage.plan || t("Standard")}</strong>
              </div>
              <div className="wt-kv-row">
                <span>{t("Credits used")}</span>
                <strong className="f-mono">
                  {(heliusUsage.creditsUsed ?? 0).toLocaleString()}
                  {heliusUsage.creditsLimit
                    ? ` / ${heliusUsage.creditsLimit.toLocaleString()}`
                    : ""}
                </strong>
              </div>
              <div className="wt-kv-row">
                <span>{t("Remaining")}</span>
                <strong className="f-mono">
                  {(heliusUsage.creditsRemaining ?? 0).toLocaleString()}
                </strong>
              </div>
              {heliusUsage.cycleEnd && (
                <div className="wt-kv-row">
                  <span>{t("Cycle ends")}</span>
                  <strong className="f-mono">{heliusUsage.cycleEnd}</strong>
                </div>
              )}
            </div>
          ) : (
            <p className="wt-field-hint">
              {t(
                "Connect Helius Admin API to monitor live cycle credit balance.",
              )}
            </p>
          )}

          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleSaveHeliusAdmin(e)}
          >
            <div className="wt-pal-key-row">
              <input
                type="text"
                aria-label={t("Helius Project ID")}
                placeholder={
                  heliusUsage?.projectIdMasked
                    ? `${t("Project ID")} (${heliusUsage.projectIdMasked})`
                    : t("Helius Project ID")
                }
                value={heliusProjectId}
                onChange={(e) => setHeliusProjectId(e.target.value)}
              />
              <input
                type="password"
                aria-label={t("Helius Admin API key")}
                placeholder={t("Admin API key…")}
                value={heliusAdminKey}
                onChange={(e) => setHeliusAdminKey(e.target.value)}
              />
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={
                  busy || !heliusProjectId.trim() || !heliusAdminKey.trim()
                }
              >
                {t("Save")}
              </button>
              {heliusUsage?.configured && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() => {
                    setHeliusProjectId("");
                    setHeliusAdminKey("");
                    void (async () => {
                      setBusy(true);
                      try {
                        const run = async (tok?: string) => {
                          setHeliusUsage(
                            await saveHeliusAdminCredentials(core, "", "", tok),
                          );
                          setNotice(t("Helius billing credentials cleared"));
                        };
                        if (runWithStepUp) {
                          await runWithStepUp("rpc", "helius-usage", run);
                        } else {
                          await run();
                        }
                      } finally {
                        setBusy(false);
                      }
                    })();
                  }}
                >
                  {t("Clear")}
                </button>
              )}
            </div>
          </form>
        </div>
      </div>

      <div className="wt-wcard">
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Shield size={14} aria-hidden="true" />
            <h3>{t("Per-Engine Solana RPC Quotas")}</h3>
          </div>
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={busy || !heliusQuota}
            onClick={() => void handleSaveAllEngineCaps()}
          >
            {t("Save Engine Caps")}
          </button>
        </div>
        <div className="wt-engine-quota-list">
          {ENGINE_DEFS.map((def) => {
            const bySource = heliusQuota?.bySource ?? {};
            const used =
              def.key === "wallets"
                ? (bySource.wallets ?? 0) + (bySource.balance ?? 0)
                : (bySource[def.key] ?? 0);
            const isPaused = Boolean(
              heliusQuota?.pausedEngines?.includes(def.key),
            );
            const capVal = engineCaps[def.key] ?? "";
            return (
              <div key={def.key} className="wt-engine-quota-row">
                <strong>{t(def.label)}</strong>
                <span className="f-mono wt-wmeta-note">
                  {`${used.toLocaleString()} ${t("credits today")}`}
                  {Number(capVal) > 0
                    ? ` / ${Number(capVal).toLocaleString()}`
                    : ` · ${t("Unlimited")}`}
                </span>
                <input
                  type="number"
                  min={0}
                  step={100}
                  className="wt-engine-cap-input"
                  aria-label={`${t(def.label)} ${t("daily cap")}`}
                  placeholder={t("Unlimited")}
                  value={capVal}
                  onChange={(e) =>
                    setEngineCaps((prev) => ({
                      ...prev,
                      [def.key]: e.target.value,
                    }))
                  }
                />
                <button
                  type="button"
                  className="f-icon-btn"
                  disabled={busy || !heliusQuota}
                  data-tooltip={
                    isPaused ? t("Resume engine") : t("Pause engine")
                  }
                  aria-label={
                    isPaused
                      ? `${t("Resume")} ${t(def.label)}`
                      : `${t("Pause")} ${t(def.label)}`
                  }
                  onClick={() => void handleToggleEnginePause(def.key)}
                >
                  {isPaused ? (
                    <Play size={12} aria-hidden="true" />
                  ) : (
                    <Pause size={12} aria-hidden="true" />
                  )}
                </button>
              </div>
            );
          })}
        </div>
      </div>

      <div className="wt-wcard">
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Shield size={14} aria-hidden="true" />
            <h3>{t("RPC Quotas")}</h3>
          </div>
        </div>
        <ServiceQuotasSection
          core={core}
          category="data_api"
          serviceIds={["helius", "evm_rpc"]}
          compact
          t={t}
        />
      </div>
    </section>
  );
}
