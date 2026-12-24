import { useCallback, useEffect, useState } from "react";
import { Database, ExternalLink, Pause, Play, Shield } from "../../icons";
import type { RunWithStepUpFn } from "./useWalletActions";
import { HeliusSettings } from "./HeliusSettings";
import {
  listServiceQuotas,
  upsertServiceQuota,
  type CoreRequestOnly,
  type ServiceQuotaRule,
} from "../../wallets";
import { ServiceQuotasSection } from "../ServiceQuotasSection";

const ENGINE_DEFS = [
  { key: "mine", label: "Mining" },
  { key: "wallets", label: "Wallets & Stats" },
  { key: "trade", label: "Trading" },
  { key: "watch", label: "Watchlist" },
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
  runWithStepUp: RunWithStepUpFn;
  onOpenDataHub?: () => void;
  onError?: (msg: string) => void;
  onNotice?: (msg: string) => void;
  t: (key: string) => string;
}) {
  const [heliusQuota, setHeliusQuota] = useState<ServiceQuotaRule | null>(null);
  const [engineCaps, setEngineCaps] = useState<Record<string, string>>({});

  const [busy, setBusy] = useState(false);
  const request = core.request;
  const loadQuotas = useCallback(async () => {
    try {
      const { quotas } = await listServiceQuotas({ request });
      const rule = quotas?.find((q) => q.serviceId === "helius") ?? null;
      setHeliusQuota(rule);
      const caps: Record<string, string> = {};
      for (const { key } of ENGINE_DEFS) {
        const val = rule?.engineLimits?.[key];
        caps[key] = val && val > 0 ? String(val) : "";
      }
      setEngineCaps(caps);
    } catch {
      onError?.(t("Could not load service quotas"));
    }
  }, [request, onError, t]);
  useEffect(() => {
    void loadQuotas();
  }, [loadQuotas]);

  async function handleSaveEnginePolicies(
    nextLimits: Record<string, number>,
    nextPaused: string[],
  ) {
    if (!heliusQuota) return;
    setBusy(true);
    try {
      const res = await upsertServiceQuota(core, {
        ...heliusQuota,
        engineLimits: nextLimits,
        pausedEngines: nextPaused,
      });
      setHeliusQuota(res.quota);
      onNotice?.(t("Engine RPC quota updated"));
    } catch (err) {
      onError?.(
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

  return (
    <section className="wt-wmain wt-usage-grid" aria-label={t("RPC & Usage")}>
      <div className="wt-usage-cards">
        <div
          className="wt-wcard wt-usage-rpc-card wt-helius-card"
          data-testid="usage-solana-rpc-card"
        >
          <HeliusSettings
            core={core}
            runWithStepUp={runWithStepUp}
            busy={busy}
            t={t}
            onRefresh={loadQuotas}
          />
          <ServiceQuotasSection
            core={core}
            category="data_api"
            serviceIds={["helius"]}
            compact
            t={t}
          />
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
