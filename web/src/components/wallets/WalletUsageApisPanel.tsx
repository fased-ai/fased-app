import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  Activity,
  CircleHelp,
  Database,
  ExternalLink,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Settings2,
  Shield,
  Trash2,
} from "../../icons";
import { Dialog } from "../shared";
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
  onOpenDataHub,
  onError,
  onNotice,
  t,
}: {
  core: CoreRequestOnly;
  runWithStepUp?: (
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
  ) => Promise<boolean | void>;
  onOpenDataHub?: () => void;
  onError?: (msg: string) => void;
  onNotice?: (msg: string) => void;
  t: (key: string) => string;
}) {
  const [heliusUsage, setHeliusUsage] = useState<HeliusUsageReport | null>(
    null,
  );
  const [heliusLabel, setHeliusLabel] = useState("");
  const [heliusProjectId, setHeliusProjectId] = useState("");
  const [heliusApiKey, setHeliusApiKey] = useState("");
  const [heliusLowPct, setHeliusLowPct] = useState("20");
  const [heliusLoading, setHeliusLoading] = useState(false);

  const [heliusQuota, setHeliusQuota] = useState<ServiceQuotaRule | null>(null);
  const [engineCaps, setEngineCaps] = useState<Record<string, string>>({});

  const [busy, setBusy] = useState(false);
  const [heliusModalOpen, setHeliusModalOpen] = useState(false);
  const setNotice = useCallback(
    (msg: string) => {
      if (msg.trim()) onNotice?.(msg);
    },
    [onNotice],
  );
  const setError = useCallback(
    (msg: string) => {
      if (msg.trim()) onError?.(msg);
    },
    [onError],
  );

  const coreRequest = core.request;
  const loadAll = useCallback(async () => {
    setHeliusLoading(true);
    try {
      const reqCore: CoreRequestOnly = { request: coreRequest };
      const [hRes, qRes] = await Promise.allSettled([
        fetchHeliusAdminUsage(reqCore),
        listServiceQuotas(reqCore),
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
  }, [coreRequest]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  async function handleSaveHeliusProject(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    const pid = heliusProjectId.trim();
    const key = heliusApiKey.trim();
    const lbl = heliusLabel.trim();
    const threshold = Math.max(1, Math.min(90, Number(heliusLowPct) || 20));
    const run = async (stepUpToken?: string) => {
      const next = await saveHeliusAdminCredentials(
        core,
        pid,
        key,
        stepUpToken,
        { action: "upsert", label: lbl, lowCreditPct: threshold },
      );
      setHeliusUsage(next);
      setHeliusLabel("");
      setHeliusProjectId("");
      setHeliusApiKey("");
      setNotice(t("Helius RPC project saved"));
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

  async function handleRemoveHeliusProject(projectEntryId: string) {
    setBusy(true);
    setError("");
    setNotice("");
    const run = async (stepUpToken?: string) => {
      const next = await saveHeliusAdminCredentials(core, "", "", stepUpToken, {
        action: "delete",
        id: projectEntryId,
      });
      setHeliusUsage(next);
      setNotice(t("Helius RPC project removed"));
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
          : t("Could not remove Helius project"),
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

  const heliusProjects = heliusUsage?.projects ?? [];
  const heliusRemainingPct =
    heliusUsage?.pctRemaining !== undefined
      ? heliusUsage.pctRemaining
      : heliusUsage?.creditsLimit && heliusUsage.creditsLimit > 0
        ? Math.round(
            ((heliusUsage.creditsRemaining ?? 0) / heliusUsage.creditsLimit) *
              1000,
          ) / 10
        : 0;
  const heliusLowWarn = Boolean(
    heliusUsage?.configured &&
    (heliusUsage.lowAlert ||
      (heliusUsage.creditsLimit && heliusRemainingPct <= 20)),
  );

  return (
    <section className="wt-wmain wt-usage-grid" aria-label={t("RPC & Usage")}>
      <div className="wt-usage-cards">
        <div
          className="wt-wcard wt-usage-rpc-card wt-helius-card"
          data-testid="usage-solana-rpc-card"
        >
          <div className="wt-helius-sync-bar">
            <div className="wt-helius-sync-left">
              <Activity size={14} aria-hidden="true" />
              <h3>{t("Solana RPC")}</h3>
              {!heliusUsage?.configured && (
                <span className="f-pill">{t("Public / Custom")}</span>
              )}
              {heliusLowWarn && (
                <span className="wt-notice-warn">
                  {`${t("Low Helius credits")} (${heliusRemainingPct}% ${t("left")})`}
                </span>
              )}
            </div>
            <div className="wt-helius-sync-actions">
              <button
                type="button"
                className="wt-btn-soft"
                disabled={heliusLoading || busy}
                onClick={() => void loadAll()}
              >
                <RefreshCw
                  size={13}
                  className={heliusLoading ? "is-spin" : undefined}
                  aria-hidden="true"
                />
                <span>{t("Refresh")}</span>
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setHeliusModalOpen(true)}
              >
                <Plus size={13} aria-hidden="true" />
                <span>{t("Helius")}</span>
              </button>
              {heliusUsage?.configured && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => setHeliusModalOpen(true)}
                >
                  <Settings2 size={13} aria-hidden="true" />
                  <span>{t("Manage")}</span>
                </button>
              )}
            </div>
          </div>

          <ServiceQuotasSection
            core={core}
            category="data_api"
            serviceIds={["helius"]}
            compact
            t={t}
          />

          {heliusUsage?.configured && heliusProjects.length > 0 && (
            <div className="wt-helius-project-list">
              {heliusProjects.map((p) => {
                const remPct =
                  p.pctRemaining ??
                  (p.creditsLimit && p.creditsLimit > 0
                    ? Math.round((p.creditsRemaining / p.creditsLimit) * 1000) /
                      10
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
        </div>

        <div
          className="wt-wcard wt-usage-rpc-card"
          data-testid="usage-evm-rpc-card"
        >
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Shield size={14} aria-hidden="true" />
              <h3>{t("EVM RPC")}</h3>
            </div>
            {onOpenDataHub && (
              <button
                type="button"
                className="wt-btn-soft"
                data-testid="usage-open-data-hub-btn"
                onClick={onOpenDataHub}
              >
                <Database size={13} aria-hidden="true" />
                <span>{t("Market & On-Chain APIs")}</span>
                <ExternalLink size={11} aria-hidden="true" />
              </button>
            )}
          </div>
          <ServiceQuotasSection
            core={core}
            category="data_api"
            serviceIds={["evm_rpc"]}
            compact
            t={t}
          />
        </div>
      </div>

      {heliusModalOpen && (
        <Dialog
          onClose={() => setHeliusModalOpen(false)}
          title={t("Helius RPC Projects")}
        >
          <div className="wt-form-stack">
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
                        {`${p.projectIdMasked || p.id} · ${p.creditsRemaining.toLocaleString()} ${t("credits left")}`}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="f-icon-btn"
                      disabled={busy}
                      aria-label={`${t("Remove")} ${p.label}`}
                      data-tooltip={t("Remove")}
                      onClick={() => void handleRemoveHeliusProject(p.id)}
                    >
                      <Trash2 size={13} aria-hidden="true" />
                    </button>
                  </div>
                ))}
              </div>
            )}

            <form
              className="wt-form-stack"
              onSubmit={(e) => void handleSaveHeliusProject(e)}
            >
              <div className="wt-wform-row2">
                <div className="wt-field">
                  <label htmlFor="helius-proj-label">
                    {t("Label (optional)")}
                  </label>
                  <input
                    id="helius-proj-label"
                    type="text"
                    placeholder="Mainnet Node"
                    value={heliusLabel}
                    onChange={(e) => setHeliusLabel(e.target.value)}
                  />
                </div>
                <div className="wt-field">
                  <label htmlFor="helius-low-pct">
                    {t("Low-credit alert (%)")}
                  </label>
                  <input
                    id="helius-low-pct"
                    type="number"
                    min={1}
                    max={90}
                    value={heliusLowPct}
                    onChange={(e) => setHeliusLowPct(e.target.value)}
                  />
                </div>
              </div>
              <div className="wt-field">
                <label htmlFor="helius-project-id">
                  {t("Helius Project ID")}
                </label>
                <input
                  id="helius-project-id"
                  type="text"
                  placeholder={t(
                    "Paste Project ID from Helius Project Settings",
                  )}
                  value={heliusProjectId}
                  onChange={(e) => setHeliusProjectId(e.target.value)}
                />
              </div>
              <div className="wt-field">
                <label htmlFor="helius-api-key">{t("Helius API key")}</label>
                <input
                  id="helius-api-key"
                  type="password"
                  placeholder={t("Paste regular Helius API key…")}
                  value={heliusApiKey}
                  onChange={(e) => setHeliusApiKey(e.target.value)}
                />
              </div>
              <div className="wt-dialog-actions">
                {heliusUsage?.configured && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => {
                      setHeliusLabel("");
                      setHeliusProjectId("");
                      setHeliusApiKey("");
                      void (async () => {
                        setBusy(true);
                        try {
                          const run = async (tok?: string) => {
                            setHeliusUsage(
                              await saveHeliusAdminCredentials(
                                core,
                                "",
                                "",
                                tok,
                                { action: "clear" },
                              ),
                            );
                            setNotice(t("Helius RPC credentials cleared"));
                            setHeliusModalOpen(false);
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
                    {t("Clear all")}
                  </button>
                )}
                <button
                  type="submit"
                  className="wt-btn-rose-sm"
                  disabled={
                    busy || !heliusProjectId.trim() || !heliusApiKey.trim()
                  }
                >
                  {t("Add Helius Project")}
                </button>
              </div>
            </form>
          </div>
        </Dialog>
      )}

      <div className="wt-wcard" data-testid="usage-engine-quotas-card">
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
                <div className="wt-engine-quota-meta">
                  <strong>{t(def.label)}</strong>
                  <span className="f-mono wt-wmeta-note">
                    {`${used.toLocaleString()} ${t("credits today")}`}
                    {Number(capVal) > 0
                      ? ` / ${Number(capVal).toLocaleString()}`
                      : ` · ${t("Unlimited")}`}
                  </span>
                </div>
                <div className="wt-engine-quota-controls">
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
              </div>
            );
          })}
        </div>
      </div>
    </section>
  );
}
