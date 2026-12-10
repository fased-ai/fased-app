import "../../pages/NewsWorkspace.css";
import { useCallback, useEffect, useState } from "react";
import { Radio, RefreshCw, ShieldCheck, Sparkles } from "../../icons";
import { notifyDataPluginsChanged } from "../../data-plugins";
import {
  auditXListMembership,
  fetchIntelPacks,
  fetchSourceScorecards,
  fetchTriageConfig,
  fetchXListStatus,
  saveTriageConfig,
  saveXListConfig,
  toggleIntelPack,
  type SourcePackStatus,
  type SourceScorecard,
  type Stage2TriageConfig,
  type XListStatus,
  type XMembershipAuditResult,
} from "../../news";
import type { AgentV2CoreClient } from "../../agents-v2";
import { ToggleSwitch } from "../shared";

type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export interface NewsDataHubExtrasProps {
  core: CoreRequestOnly;
  t: (key: string) => string;
  onPacksChanged?: () => void;
}

export function NewsDataHubExtras({
  core,
  t,
  onPacksChanged,
}: NewsDataHubExtrasProps) {
  const [packs, setPacks] = useState<SourcePackStatus[]>([]);
  const [scorecards, setScorecards] = useState<SourceScorecard[]>([]);
  const [triageCfg, setTriageCfg] = useState<Stage2TriageConfig | null>(null);
  const [xStatus, setXStatus] = useState<XListStatus | null>(null);

  const [xListId, setXListId] = useState("");
  const [xBearer, setXBearer] = useState("");
  const [xDailyLimit, setXDailyLimit] = useState("650");
  const [xAudit, setXAudit] = useState<XMembershipAuditResult | null>(null);

  const [busy, setBusy] = useState(false);
  const [statusMsg, setStatusMsg] = useState("");
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    setBusy(true);
    setError("");
    try {
      const [pkRes, scRes, trRes, xlRes] = await Promise.all([
        fetchIntelPacks(core),
        fetchSourceScorecards(core),
        fetchTriageConfig(core),
        fetchXListStatus(core),
      ]);
      setPacks(pkRes.packs ?? []);
      setScorecards(scRes.scorecards ?? []);
      setTriageCfg(trRes);
      setXStatus(xlRes);
      setXListId(xlRes.listId || "");
      setXDailyLimit(String(xlRes.dailyPostLimit || 650));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load news settings"),
      );
    } finally {
      setBusy(false);
    }
  }, [core, t]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  async function onTogglePack(pack: SourcePackStatus) {
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const res = await toggleIntelPack(core, pack.id, !pack.allEnabled);
      setPacks(res.packs ?? []);
      notifyDataPluginsChanged();
      onPacksChanged?.();
      setStatusMsg(
        `${pack.name}: ${res.enabled ? t("Enabled") : t("Disabled")} (${res.updated})`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Pack update failed"));
    } finally {
      setBusy(false);
    }
  }

  async function onSaveTriage(e: React.FormEvent) {
    e.preventDefault();
    if (!triageCfg) return;
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const saved = await saveTriageConfig(core, triageCfg);
      setTriageCfg(saved);
      setStatusMsg(t("Stage-2 triage saved"));
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : t("Failed to save triage settings"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onSaveXList(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const saved = await saveXListConfig(core, {
        listId: xListId.trim(),
        bearerToken: xBearer.trim() || undefined,
        dailyPostLimit: Number.parseInt(xDailyLimit, 10) || 650,
      });
      setXStatus(saved);
      setXBearer("");
      setStatusMsg(t("X List configuration saved"));
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save X List"));
    } finally {
      setBusy(false);
    }
  }

  async function onAuditXList() {
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const res = await auditXListMembership(core);
      setXAudit(res);
      setStatusMsg(
        `${res.listName || res.listId}: ${res.memberCount} ${t("members")}`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Audit failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="nws-hub-extras" data-testid="news-data-hub-extras">
      {error && <p role="alert">{error}</p>}
      {statusMsg && (
        <p className="subtle" role="status">
          {statusMsg}
        </p>
      )}

      {/* 1. Curated Source Packs */}
      <section className="nws-hub-section" data-testid="news-source-packs">
        <div className="settings-modal-row">
          <strong className="nws-hub-title">
            <Radio size={13} aria-hidden="true" />
            <span>{t("Curated Source Packs")}</span>
          </strong>
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh")}
            disabled={busy}
            onClick={() => void loadAll()}
          >
            <RefreshCw size={13} className={busy ? "spin" : ""} />
          </button>
        </div>
        <div className="nws-pack-grid">
          {packs.map((pk) => (
            <div key={pk.id} className="nws-pack-card">
              <div className="nws-pack-top">
                <strong>{pk.name}</strong>
                <span className="f-mono nws-pill-count">
                  {`${pk.enabledCount}/${pk.totalCount}`}
                </span>
              </div>
              <button
                type="button"
                className={pk.allEnabled ? "secondary" : "primary"}
                data-testid={`pack-toggle-${pk.id}`}
                disabled={busy}
                onClick={() => void onTogglePack(pk)}
              >
                {pk.allEnabled ? t("Disable pack") : t("Enable pack")}
              </button>
            </div>
          ))}
        </div>
      </section>

      {/* 2. Stage-2 Local Loopback LLM Triage */}
      {triageCfg && (
        <form
          className="nws-hub-section"
          onSubmit={(e) => void onSaveTriage(e)}
          data-testid="news-stage2-triage-form"
        >
          <div className="settings-modal-row">
            <strong className="nws-hub-title">
              <Sparkles size={13} aria-hidden="true" />
              <span>{t("Stage-2 Local LLM Triage")}</span>
            </strong>
            <ToggleSwitch
              checked={triageCfg.enabled}
              label={t("Enable Stage-2 LLM Triage")}
              hideLabel
              onChange={(checked) =>
                setTriageCfg({ ...triageCfg, enabled: checked })
              }
            />
          </div>
          <div className="nws-hub-form-row">
            <label className="nws-hub-field">
              <span>{t("Loopback Endpoint")}</span>
              <input
                type="text"
                value={triageCfg.localEndpoint ?? ""}
                placeholder="http://127.0.0.1:11434/v1"
                onChange={(e) =>
                  setTriageCfg({
                    ...triageCfg,
                    localEnabled: true,
                    localEndpoint: e.target.value,
                  })
                }
              />
            </label>
            <label className="nws-hub-field">
              <span>{t("Model")}</span>
              <input
                type="text"
                value={triageCfg.localModel ?? ""}
                placeholder="qwen2.5:14b"
                onChange={(e) =>
                  setTriageCfg({ ...triageCfg, localModel: e.target.value })
                }
              />
            </label>
            <label className="nws-hub-field nws-hub-field-sm">
              <span>{t("Cloud Escalate ≥")}</span>
              <input
                type="number"
                min={50}
                max={100}
                value={triageCfg.escalateThreshold}
                onChange={(e) =>
                  setTriageCfg({
                    ...triageCfg,
                    escalateThreshold:
                      Number.parseInt(e.target.value, 10) || 80,
                  })
                }
              />
            </label>
            <label className="nws-hub-check">
              <input
                type="checkbox"
                checked={Boolean(triageCfg.autoTriage)}
                onChange={(e) =>
                  setTriageCfg({
                    ...triageCfg,
                    autoTriage: e.target.checked,
                  })
                }
              />
              <span>{t("Auto-triage breaking")}</span>
            </label>
            <label className="nws-hub-check">
              <input
                type="checkbox"
                checked={triageCfg.escalateToCloud}
                onChange={(e) =>
                  setTriageCfg({
                    ...triageCfg,
                    escalateToCloud: e.target.checked,
                  })
                }
              />
              <span>{t("Cloud escalate")}</span>
            </label>
            <button type="submit" className="secondary" disabled={busy}>
              {t("Save")}
            </button>
          </div>
        </form>
      )}

      {/* 3. X API v2 Single-List Poller */}
      <form
        className="nws-hub-section"
        onSubmit={(e) => void onSaveXList(e)}
        data-testid="news-xlist-form"
      >
        <div className="settings-modal-row">
          <strong className="nws-hub-title">
            <ShieldCheck size={13} aria-hidden="true" />
            <span>{t("X API v2 Single-List")}</span>
          </strong>
          {xStatus && (
            <span className="f-mono nws-pill-count">
              {`${xStatus.budget.dailySettled}/${xStatus.budget.dailyLimit}d · ${xStatus.budget.monthlySettled}/${xStatus.budget.monthlyLimit}m · $${(xStatus.budget.monthlyCostMicroUsd / 1_000_000).toFixed(2)}`}
            </span>
          )}
        </div>
        <div className="nws-hub-form-row">
          <label className="nws-hub-field">
            <span>{t("List ID")}</span>
            <input
              type="text"
              value={xListId}
              placeholder="1900000000000000000"
              onChange={(e) => setXListId(e.target.value)}
            />
          </label>
          <label className="nws-hub-field">
            <span>
              {xStatus?.hasBearerToken
                ? `${t("Bearer Token")} (${xStatus.bearerMasked || "saved"})`
                : t("Bearer Token")}
            </span>
            <input
              type="password"
              autoComplete="off"
              value={xBearer}
              placeholder={xStatus?.hasBearerToken ? "••••••••" : "AAAA..."}
              onChange={(e) => setXBearer(e.target.value)}
            />
          </label>
          <label className="nws-hub-field nws-hub-field-sm">
            <span>{t("Daily cap")}</span>
            <input
              type="number"
              min={5}
              max={10000}
              value={xDailyLimit}
              onChange={(e) => setXDailyLimit(e.target.value)}
            />
          </label>
          <button type="submit" className="secondary" disabled={busy}>
            {t("Save")}
          </button>
          <button
            type="button"
            className="secondary"
            disabled={busy || !xListId.trim()}
            onClick={() => void onAuditXList()}
          >
            {t("Audit ($0)")}
          </button>
        </div>
        {xAudit && (
          <p className="subtle f-mono">
            {`${xAudit.listName || xAudit.listId} · ${xAudit.memberCount} members${xAudit.issues?.length ? ` · ${xAudit.issues.join(", ")}` : " · OK"}`}
          </p>
        )}
      </form>

      {/* 4. Source Alpha Scorecard */}
      <section className="nws-hub-section" data-testid="news-source-scorecard">
        <div className="settings-modal-row">
          <strong className="nws-hub-title">
            <span>{t("Source Alpha Scorecard")}</span>
          </strong>
          <span className="f-mono nws-pill-count">{scorecards.length}</span>
        </div>
        {scorecards.length > 0 ? (
          <div className="nws-scorecard-table f-table">
            <div className="f-row nws-scorecard-head f-mono">
              <span>{t("Source")}</span>
              <span>{t("Lane")}</span>
              <span>{t("Items")}</span>
              <span>{t("First")}</span>
              <span>{t("Median Lag")}</span>
              <span>{t("Corrob")}</span>
            </div>
            {scorecards.slice(0, 20).map((sc) => (
              <div key={sc.sourceId} className="f-row nws-scorecard-row">
                <span className="nws-scorecard-name">{sc.sourceName}</span>
                <span className="f-mono">{sc.lane}</span>
                <span className="f-mono">{sc.itemsIngested}</span>
                <strong className="f-mono">{sc.firstToBreakCount}</strong>
                <span className="f-mono">{`${sc.medianLagSec.toFixed(0)}s`}</span>
                <span className="f-mono">{`${Math.round(sc.corroborationRate * 100)}%`}</span>
              </div>
            ))}
          </div>
        ) : (
          <p className="subtle">
            {t(
              "Sync feeds to populate empirical source lag and corroboration metrics.",
            )}
          </p>
        )}
      </section>
    </div>
  );
}
