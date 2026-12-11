import "../../pages/NewsWorkspace.css";
import { useCallback, useEffect, useState, type ReactNode } from "react";
import { Radio, RefreshCw, ShieldCheck, Sparkles } from "../../icons";
import { notifyDataPluginsChanged } from "../../data-plugins";
import {
  auditXListMembership,
  bulkToggleDirectory,
  deleteIntelSource,
  fetchCuratedXCatalog,
  fetchIntelDirectory,
  fetchIntelPacks,
  fetchIntelSources,
  fetchSourceScorecards,
  fetchTriageConfig,
  fetchXListStatus,
  saveIntelSource,
  saveTriageConfig,
  saveXListConfig,
  testIntelConnector,
  toggleDirectoryEntry,
  toggleIntelPack,
  toggleIntelSource,
  type DirectoryEntry,
  type DirectoryResponse,
  type IntelConnectorTarget,
  type IntelConnectorTestResult,
  type IntelSource,
  type SourcePackStatus,
  type SourceScorecard,
  type Stage2TriageConfig,
  type XListStatus,
  type XMembershipAuditResult,
} from "../../news";
import { formatLanguageLabel } from "./live-streams-catalog";
import type { AgentV2CoreClient } from "../../agents-v2";
import { ToggleSwitch } from "../shared";

type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export interface NewsDataHubExtrasProps {
  core: CoreRequestOnly;
  t: (key: string) => string;
  onPacksChanged?: () => void;
  apiPluginsPanel?: ReactNode;
}

type MacroHubTab = "packs" | "directory" | "ai" | "health";

export function NewsDataHubExtras({
  core,
  t,
  onPacksChanged,
  apiPluginsPanel,
}: NewsDataHubExtrasProps) {
  const [macroTab, setMacroTab] = useState<MacroHubTab>("packs");
  const [activeSearch, setActiveSearch] = useState("");
  const [packs, setPacks] = useState<SourcePackStatus[]>([]);
  const [scorecards, setScorecards] = useState<SourceScorecard[]>([]);
  const [triageCfg, setTriageCfg] = useState<Stage2TriageConfig | null>(null);
  const [xStatus, setXStatus] = useState<XListStatus | null>(null);

  const [xListId, setXListId] = useState("");
  const [xBearer, setXBearer] = useState("");
  const [xDailyLimit, setXDailyLimit] = useState("650");
  const [xAudit, setXAudit] = useState<XMembershipAuditResult | null>(null);

  const [tgHandle, setTgHandle] = useState("");
  const [tgCategory, setTgCategory] = useState("crypto");
  const [allSources, setAllSources] = useState<IntelSource[]>([]);
  const [dirQuery, setDirQuery] = useState("");
  const [dirLang, setDirLang] = useState("");
  const [dirTopic, setDirTopic] = useState("");
  const [dirRegion, setDirRegion] = useState("");
  const [dirMethod, setDirMethod] = useState("");
  const [dirEnabledOnly, setDirEnabledOnly] = useState(false);
  const [dirLimit, setDirLimit] = useState(40);
  const [directory, setDirectory] = useState<DirectoryResponse | null>(null);
  const [dirBusy, setDirBusy] = useState(false);
  const [probeBusy, setProbeBusy] = useState<string>("");
  const [probeResults, setProbeResults] = useState<
    Record<string, IntelConnectorTestResult>
  >({});

  const [busy, setBusy] = useState(false);
  const [statusMsg, setStatusMsg] = useState("");
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    setBusy(true);
    setError("");
    try {
      const [pkRes, scRes, trRes, xlRes, srcRes] = await Promise.all([
        fetchIntelPacks(core),
        fetchSourceScorecards(core),
        fetchTriageConfig(core),
        fetchXListStatus(core),
        fetchIntelSources(core).catch(() => ({ sources: [], count: 0 })),
      ]);
      setPacks(pkRes.packs ?? []);
      setScorecards(scRes.scorecards ?? []);
      setTriageCfg(trRes);
      setXStatus(xlRes);
      setXListId(xlRes.listId || "");
      setXDailyLimit(String(xlRes.dailyPostLimit || 650));
      setAllSources(srcRes.sources ?? []);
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

  const loadDirectory = useCallback(async () => {
    setDirBusy(true);
    try {
      const res = await fetchIntelDirectory(core, {
        lang: dirLang || undefined,
        topic: dirTopic || undefined,
        region: dirRegion || undefined,
        method: dirMethod || undefined,
        q: dirQuery.trim() || undefined,
        enabledOnly: dirEnabledOnly,
        offset: 0,
        limit: dirLimit,
      });
      setDirectory(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load news settings"),
      );
    } finally {
      setDirBusy(false);
    }
  }, [
    core,
    dirLang,
    dirTopic,
    dirRegion,
    dirMethod,
    dirQuery,
    dirEnabledOnly,
    dirLimit,
    t,
  ]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      void loadDirectory();
    }, 160);
    return () => window.clearTimeout(timer);
  }, [loadDirectory]);

  async function onToggleDirectoryItem(
    item: DirectoryEntry,
    nextEnabled: boolean,
  ) {
    setBusy(true);
    setError("");
    try {
      await toggleDirectoryEntry(core, item.id, nextEnabled);
      notifyDataPluginsChanged();
      onPacksChanged?.();
      await Promise.all([loadDirectory(), loadAll()]);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to update source"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onBulkEnableVisible() {
    const ids = (directory?.items ?? [])
      .filter((it) => !it.enabled)
      .slice(0, 15)
      .map((it) => it.id);
    if (ids.length === 0) return;
    setBusy(true);
    setError("");
    try {
      const res = await bulkToggleDirectory(core, ids, true);
      notifyDataPluginsChanged();
      onPacksChanged?.();
      setStatusMsg(`${t("Enabled")}: ${res.updated}`);
      await Promise.all([loadDirectory(), loadAll()]);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to update source"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onTogglePack(pack: SourcePackStatus) {
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const res = await toggleIntelPack(core, pack.id, !pack.allEnabled);
      setPacks(res.packs ?? []);
      notifyDataPluginsChanged();
      onPacksChanged?.();
      void loadDirectory();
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

  async function onTestConnector(
    target: IntelConnectorTarget,
    extra?: { channel?: string; endpoint?: string; model?: string },
  ) {
    setProbeBusy(target);
    setError("");
    try {
      const res = await testIntelConnector(core, { target, ...extra });
      setProbeResults((prev) => ({ ...prev, [target]: res }));
    } catch (err) {
      setProbeResults((prev) => ({
        ...prev,
        [target]: {
          ok: false,
          target,
          latencyMs: 0,
          error: err instanceof Error ? err.message : t("Test failed"),
        },
      }));
    } finally {
      setProbeBusy("");
    }
  }

  async function onAddTelegramChannel(e: React.FormEvent) {
    e.preventDefault();
    const raw = tgHandle.trim();
    if (!raw) return;
    const clean = raw
      .replace(/^https?:\/\/(t\.me|telegram\.me)\/(s\/)?/i, "")
      .replace(/^@/, "")
      .split("/")[0]
      .trim();
    if (!clean) return;
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      await saveIntelSource(core, {
        id: `tg-${clean.toLowerCase().replace(/[^a-z0-9_]/g, "")}`.slice(0, 60),
        name: `Telegram · @${clean}`,
        kind: "telegram_channel",
        endpoint: `@${clean}`,
        category: tgCategory,
        region: "global",
        enabled: true,
      });
      setTgHandle("");
      notifyDataPluginsChanged();
      onPacksChanged?.();
      await loadAll();
      setStatusMsg(`${t("Channel added")}: @${clean}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to save channel"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onRemoveTelegramChannel(id: string) {
    setBusy(true);
    setError("");
    try {
      await deleteIntelSource(core, id);
      notifyDataPluginsChanged();
      onPacksChanged?.();
      await loadAll();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to remove channel"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onToggleSingleSource(id: string, nextEnabled: boolean) {
    setBusy(true);
    setError("");
    try {
      const updated = await toggleIntelSource(core, id, nextEnabled);
      setAllSources((prev) =>
        prev.map((s) => (s.id === updated.id ? updated : s)),
      );
      notifyDataPluginsChanged();
      onPacksChanged?.();
      const pkRes = await fetchIntelPacks(core);
      setPacks(pkRes.packs ?? []);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to update source"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onLoadCuratedXPins() {
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const cat = await fetchCuratedXCatalog(core);
      const pins = (cat.accounts ?? []).map((a) => ({
        accountId: a.accountId,
        handle: a.handle,
        tier: a.tier,
      }));
      const saved = await saveXListConfig(core, {
        listId: xListId.trim(),
        dailyPostLimit: Number.parseInt(xDailyLimit, 10) || 650,
        pinnedAccounts: pins,
      });
      setXStatus(saved);
      setStatusMsg(`${t("Pinned WorldMonitor X accounts")}: ${pins.length}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load X catalog"),
      );
    } finally {
      setBusy(false);
    }
  }

  const tgSources = allSources.filter((s) => s.kind === "telegram_channel");
  const sourceById = new Map(allSources.map((s) => [s.id, s]));
  const activeSources = allSources.filter((s) => s.enabled);
  const erroredSources = activeSources.filter((s) =>
    Boolean(s.lastError && s.lastError.trim()),
  );
  const healthyActiveCount = activeSources.length - erroredSources.length;
  const activeSearchLower = activeSearch.trim().toLowerCase();
  const filteredActiveSources = activeSearchLower
    ? activeSources.filter(
        (s) =>
          s.name.toLowerCase().includes(activeSearchLower) ||
          s.id.toLowerCase().includes(activeSearchLower) ||
          (s.category || "").toLowerCase().includes(activeSearchLower),
      )
    : activeSources;
  const dirItems = directory?.items ?? [];
  const disabledVisibleCount = dirItems.filter((it) => !it.enabled).length;

  return (
    <div className="nws-hub-extras" data-testid="news-data-hub-extras">
      <div
        className="nws-macro-subtabs"
        role="tablist"
        data-testid="macro-hub-tabs"
        aria-label={t("Macro & News")}
      >
        {(
          [
            ["packs", "Active & Packs", activeSources.length],
            ["directory", "Directory", directory?.total ?? allSources.length],
            ["ai", "AI & APIs", 0],
            ["health", "Health & Scorecard", erroredSources.length],
          ] as const
        ).map(([id, label, count]) => (
          <button
            key={id}
            type="button"
            role="tab"
            data-testid={`macro-subtab-${id}`}
            aria-selected={macroTab === id}
            className={`wt-subbar-tab ${macroTab === id ? "is-active" : ""}`}
            onClick={() => setMacroTab(id)}
          >
            <span>{t(label)}</span>
            {count > 0 && (
              <span
                className={`f-tab-count f-mono ${id === "health" && erroredSources.length > 0 ? "is-err" : ""}`}
              >
                {count}
              </span>
            )}
          </button>
        ))}
        <button
          type="button"
          className="icon-button nws-macro-refresh-btn"
          aria-label={t("Refresh")}
          title={t("Refresh")}
          disabled={busy}
          onClick={() => void loadAll()}
        >
          <RefreshCw size={13} className={busy ? "spin" : ""} />
        </button>
      </div>

      {error && <p role="alert">{error}</p>}
      {statusMsg && (
        <p className="subtle" role="status">
          {statusMsg}
        </p>
      )}

      {/* TAB 1: Active & Packs */}
      {macroTab === "packs" && (
        <>
          <section className="nws-hub-section" data-testid="news-source-packs">
            <div className="settings-modal-row">
              <strong className="nws-hub-title">
                <Radio size={13} aria-hidden="true" />
                <span>{t("Curated Source Packs")}</span>
              </strong>
              <span className="f-mono nws-pill-count">
                {`${activeSources.length} ${t("Active")}`}
              </span>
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

          <section
            className="nws-hub-section"
            data-testid="news-active-feeds-list"
          >
            <div className="settings-modal-row">
              <strong className="nws-hub-title">
                <Radio size={13} aria-hidden="true" />
                <span>{t("Active Feeds")}</span>
              </strong>
              <input
                type="search"
                className="nws-active-search"
                aria-label={t("Filter sources")}
                placeholder={t("Filter sources")}
                value={activeSearch}
                onChange={(e) => setActiveSearch(e.target.value)}
              />
            </div>
            {filteredActiveSources.length === 0 ? (
              <p className="subtle">{t("No matching feeds")}</p>
            ) : (
              <div className="nws-active-feeds-scroll">
                {filteredActiveSources.map((src) => {
                  const hasErr = Boolean(src.lastError && src.lastError.trim());
                  return (
                    <div key={src.id} className="nws-catalog-row">
                      <div className="nws-catalog-info">
                        <span className="nws-active-feed-name">
                          <span
                            className="cli-status-dot"
                            data-state={hasErr ? "error" : "ready"}
                            title={hasErr ? src.lastError : t("Healthy")}
                            aria-hidden="true"
                          />
                          <strong className="nws-scorecard-name">
                            {src.name}
                          </strong>
                        </span>
                        <span className="f-mono nws-pill-count">
                          {`${(src.category || "news").toUpperCase()} · ${(src.region || "global").toUpperCase()}${hasErr ? ` · ${src.lastError!.slice(0, 60)}` : ""}`}
                        </span>
                      </div>
                      <ToggleSwitch
                        checked={src.enabled}
                        label={src.name}
                        hideLabel
                        disabled={busy}
                        onChange={(next) =>
                          void onToggleSingleSource(src.id, next)
                        }
                      />
                    </div>
                  );
                })}
              </div>
            )}
          </section>

          <form
            className="nws-hub-section"
            onSubmit={(e) => void onAddTelegramChannel(e)}
            data-testid="news-telegram-channels-form"
          >
            <div className="settings-modal-row">
              <strong className="nws-hub-title">
                <Radio size={13} aria-hidden="true" />
                <span>{t("Telegram Public Channels")}</span>
              </strong>
              <span className="f-mono nws-pill-count">
                {`${tgSources.filter((s) => s.enabled).length}/${tgSources.length}`}
              </span>
            </div>
            <div className="nws-hub-form-row">
              <label className="nws-hub-field">
                <span>{t("Channel handle")}</span>
                <input
                  type="text"
                  data-testid="telegram-channel-input"
                  value={tgHandle}
                  placeholder="@WatcherGuru"
                  onChange={(e) => setTgHandle(e.target.value)}
                />
              </label>
              <label className="nws-hub-field nws-hub-field-sm">
                <span>{t("Category")}</span>
                <select
                  value={tgCategory}
                  onChange={(e) => setTgCategory(e.target.value)}
                >
                  <option value="crypto">{t("Crypto")}</option>
                  <option value="macro">{t("Macro")}</option>
                  <option value="geopolitics">{t("Geopolitics")}</option>
                  <option value="conflict">{t("Conflict")}</option>
                  <option value="policy">{t("Policy")}</option>
                </select>
              </label>
              <button
                type="button"
                className="secondary"
                data-testid="test-telegram-channel-btn"
                disabled={busy || probeBusy === "telegram_channel"}
                onClick={() =>
                  void onTestConnector("telegram_channel", {
                    channel: tgHandle.trim() || "WatcherGuru",
                  })
                }
              >
                {probeBusy === "telegram_channel" ? t("Testing…") : t("Test")}
              </button>
              <button
                type="submit"
                className="secondary"
                data-testid="add-telegram-channel-btn"
                disabled={busy || !tgHandle.trim()}
              >
                {t("Add channel")}
              </button>
            </div>
            {probeResults.telegram_channel && (
              <p
                className={`nws-diag-status f-mono ${probeResults.telegram_channel.ok ? "is-ok" : "is-err"}`}
                data-testid="probe-result-telegram_channel"
              >
                {probeResults.telegram_channel.ok
                  ? `${probeResults.telegram_channel.detail || t("OK")} · ${probeResults.telegram_channel.latencyMs}ms`
                  : `${probeResults.telegram_channel.error || t("Failed")} · ${probeResults.telegram_channel.latencyMs}ms`}
              </p>
            )}
            {tgSources.filter((s) => !s.builtIn).length > 0 && (
              <div className="nws-diag-grid">
                {tgSources
                  .filter((s) => !s.builtIn)
                  .map((src) => (
                    <div key={src.id} className="nws-diag-chip">
                      <span className="f-mono">{src.name}</span>
                      <button
                        type="button"
                        className="secondary"
                        disabled={busy}
                        onClick={() => void onRemoveTelegramChannel(src.id)}
                      >
                        {t("Remove")}
                      </button>
                    </div>
                  ))}
              </div>
            )}
          </form>
        </>
      )}

      {/* TAB 3: AI & APIs */}
      {macroTab === "ai" && (
        <>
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
                <button
                  type="button"
                  className="secondary"
                  data-testid="test-local-llm-btn"
                  disabled={busy || probeBusy === "local_llm"}
                  onClick={() =>
                    void onTestConnector("local_llm", {
                      endpoint: triageCfg.localEndpoint,
                      model: triageCfg.localModel,
                    })
                  }
                >
                  {probeBusy === "local_llm" ? t("Testing…") : t("Test")}
                </button>
              </div>
              {probeResults.local_llm && (
                <p
                  className={`nws-diag-status f-mono ${probeResults.local_llm.ok ? "is-ok" : "is-err"}`}
                  data-testid="probe-result-local_llm"
                >
                  {probeResults.local_llm.ok
                    ? `${probeResults.local_llm.detail || t("OK")} · ${probeResults.local_llm.latencyMs}ms`
                    : `${probeResults.local_llm.error || t("Failed")} · ${probeResults.local_llm.latencyMs}ms`}
                </p>
              )}
            </form>
          )}

          {/* 2c. BYOK Connector Diagnostics */}
          <section
            className="nws-hub-section"
            data-testid="news-byok-diagnostics"
          >
            <div className="settings-modal-row">
              <strong className="nws-hub-title">
                <ShieldCheck size={13} aria-hidden="true" />
                <span>{t("Connector Diagnostics")}</span>
              </strong>
            </div>
            <div className="nws-diag-grid">
              {(
                [
                  ["x_list", "X List"],
                  ["alpaca", "Alpaca"],
                  ["finnhub", "Finnhub"],
                  ["cryptopanic", "CryptoPanic"],
                ] as const
              ).map(([target, label]) => {
                const res = probeResults[target];
                return (
                  <div key={target} className="nws-diag-chip">
                    <div className="nws-diag-chip-head">
                      <strong>{label}</strong>
                      <button
                        type="button"
                        className="secondary"
                        data-testid={`test-connector-${target}`}
                        disabled={busy || probeBusy === target}
                        onClick={() => void onTestConnector(target)}
                      >
                        {probeBusy === target ? t("Testing…") : t("Test")}
                      </button>
                    </div>
                    {res && (
                      <span
                        className={`nws-diag-status f-mono ${res.ok ? "is-ok" : "is-err"}`}
                        data-testid={`probe-result-${target}`}
                      >
                        {res.ok
                          ? `${res.detail || t("OK")} · ${res.latencyMs}ms`
                          : res.error || t("Failed")}
                      </span>
                    )}
                  </div>
                );
              })}
            </div>
          </section>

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
              <button
                type="button"
                className="secondary"
                data-testid="load-worldmonitor-x-pins-btn"
                disabled={busy}
                onClick={() => void onLoadCuratedXPins()}
              >
                {t("Pin 65 X accounts")}
              </button>
            </div>
            {xAudit && (
              <p className="subtle f-mono">
                {`${xAudit.listName || xAudit.listId} · ${xAudit.memberCount} members${xAudit.issues?.length ? ` · ${xAudit.issues.join(", ")}` : " · OK"}`}
              </p>
            )}
          </form>

          {apiPluginsPanel && (
            <section
              className="nws-hub-section"
              data-testid="news-byok-keys-panel"
            >
              <div className="settings-modal-row">
                <strong className="nws-hub-title">
                  <ShieldCheck size={13} aria-hidden="true" />
                  <span>{t("API Credentials")}</span>
                </strong>
              </div>
              {apiPluginsPanel}
            </section>
          )}
        </>
      )}

      {/* TAB 2: Global Categorized & Multilingual Feed Directory */}
      {macroTab === "directory" && (
        <section className="nws-hub-section" data-testid="news-feed-catalog">
          <div className="settings-modal-row">
            <strong className="nws-hub-title">
              <Radio size={13} aria-hidden="true" />
              <span>{t("Global Feed Directory")}</span>
            </strong>
            <div className="nws-dir-head-right">
              <span className="f-mono nws-pill-count" data-testid="dir-count">
                {directory
                  ? `${directory.enabledCount} ${t("Active")} · ${directory.filtered}/${directory.total}`
                  : `${allSources.filter((s) => s.enabled).length}/${allSources.length}`}
              </span>
              {disabledVisibleCount > 0 && (
                <button
                  type="button"
                  className="secondary"
                  data-testid="dir-enable-visible-btn"
                  disabled={busy || dirBusy}
                  onClick={() => void onBulkEnableVisible()}
                >
                  {`${t("Enable visible")} (${Math.min(15, disabledVisibleCount)})`}
                </button>
              )}
            </div>
          </div>
          <div className="nws-dir-filters">
            <label className="nws-hub-field">
              <span>{t("Filter sources")}</span>
              <input
                type="search"
                data-testid="feed-catalog-search"
                value={dirQuery}
                placeholder={t("Search feeds, tickers, Telegram…")}
                onChange={(e) => {
                  setDirQuery(e.target.value);
                  setDirLimit(40);
                }}
              />
            </label>
            <label className="nws-hub-field nws-hub-field-sm">
              <span>{t("Language")}</span>
              <select
                data-testid="dir-filter-lang"
                value={dirLang}
                onChange={(e) => {
                  setDirLang(e.target.value);
                  setDirLimit(40);
                }}
              >
                <option value="">{t("All languages")}</option>
                {(directory?.languages ?? []).map((f) => (
                  <option key={f.value} value={f.value}>
                    {`${formatLanguageLabel(f.value)} (${f.count})`}
                  </option>
                ))}
              </select>
            </label>
            <label className="nws-hub-field nws-hub-field-sm">
              <span>{t("Topic")}</span>
              <select
                data-testid="dir-filter-topic"
                value={dirTopic}
                onChange={(e) => {
                  setDirTopic(e.target.value);
                  setDirLimit(40);
                }}
              >
                <option value="">{t("All topics")}</option>
                {(directory?.topics ?? []).map((f) => (
                  <option key={f.value} value={f.value}>
                    {`${f.value} (${f.count})`}
                  </option>
                ))}
              </select>
            </label>
            <label className="nws-hub-field nws-hub-field-sm">
              <span>{t("Region")}</span>
              <select
                data-testid="dir-filter-region"
                value={dirRegion}
                onChange={(e) => {
                  setDirRegion(e.target.value);
                  setDirLimit(40);
                }}
              >
                <option value="">{t("All regions")}</option>
                {(directory?.regions ?? []).map((f) => (
                  <option key={f.value} value={f.value}>
                    {`${f.value.toUpperCase()} (${f.count})`}
                  </option>
                ))}
              </select>
            </label>
            <label className="nws-hub-field nws-hub-field-sm">
              <span>{t("Method")}</span>
              <select
                data-testid="dir-filter-method"
                value={dirMethod}
                onChange={(e) => {
                  setDirMethod(e.target.value);
                  setDirLimit(40);
                }}
              >
                <option value="">{t("All")}</option>
                <option value="direct">{t("Direct RSS")}</option>
                <option value="google_news">{t("Google News")}</option>
                <option value="telegram">{t("Telegram")}</option>
              </select>
            </label>
            <label className="nws-dir-enabled-toggle">
              <input
                type="checkbox"
                data-testid="dir-filter-enabled"
                checked={dirEnabledOnly}
                onChange={(e) => {
                  setDirEnabledOnly(e.target.checked);
                  setDirLimit(40);
                }}
              />
              <span>{t("Enabled only")}</span>
            </label>
          </div>
          <div className="nws-catalog-list" data-testid="dir-results-list">
            {dirItems.length === 0 ? (
              <p className="subtle">{t("No matching feeds")}</p>
            ) : (
              dirItems.map((item) => (
                <div
                  key={item.id}
                  className="nws-catalog-row"
                  data-testid={`catalog-source-${item.id}`}
                >
                  <div className="nws-catalog-info">
                    <strong className="nws-scorecard-name">{item.name}</strong>
                    <span className="f-mono nws-pill-count">
                      {`${item.lang.toUpperCase()} · ${item.topic} · ${item.region.toUpperCase()} · ${item.method === "telegram" ? "TG" : item.method === "google_news" ? "GN" : "RSS"}`}
                    </span>
                  </div>
                  <ToggleSwitch
                    checked={Boolean(item.enabled)}
                    label={item.name}
                    hideLabel
                    disabled={busy}
                    onChange={(next) => void onToggleDirectoryItem(item, next)}
                  />
                </div>
              ))
            )}
          </div>
          {directory && directory.filtered > dirItems.length && (
            <div className="nws-dir-more">
              <button
                type="button"
                className="secondary"
                disabled={dirBusy}
                onClick={() => setDirLimit((n) => Math.min(100, n + 40))}
              >
                {`${t("Load more feeds")} (${dirItems.length}/${directory.filtered})`}
              </button>
            </div>
          )}
        </section>
      )}

      {/* TAB 4: Health & Scorecard */}
      {macroTab === "health" && (
        <>
          <div
            className="nws-health-strip f-mono"
            data-testid="news-health-summary"
          >
            <div className="nws-health-kpi">
              <span>{t("Active")}</span>
              <strong>{activeSources.length}</strong>
            </div>
            <div className="nws-health-kpi is-ok">
              <span>{t("Healthy")}</span>
              <strong>{healthyActiveCount}</strong>
            </div>
            <div
              className={`nws-health-kpi ${erroredSources.length > 0 ? "is-err" : ""}`}
            >
              <span>{t("Errors")}</span>
              <strong>{erroredSources.length}</strong>
            </div>
          </div>

          {erroredSources.length > 0 && (
            <section
              className="nws-hub-section"
              data-testid="news-errored-feeds"
            >
              <div className="settings-modal-row">
                <strong className="nws-hub-title">
                  <span>{t("Needs attention")}</span>
                </strong>
                <span className="f-mono nws-pill-count">
                  {erroredSources.length}
                </span>
              </div>
              <div className="nws-active-feeds-scroll">
                {erroredSources.map((src) => (
                  <div key={src.id} className="nws-catalog-row">
                    <div className="nws-catalog-info">
                      <strong className="nws-scorecard-name">{src.name}</strong>
                      <span className="f-mono nws-diag-status is-err">
                        {src.lastError}
                      </span>
                    </div>
                    <button
                      type="button"
                      className="secondary"
                      disabled={busy}
                      onClick={() => void onToggleSingleSource(src.id, false)}
                    >
                      {t("Mute")}
                    </button>
                  </div>
                ))}
              </div>
            </section>
          )}

          <section
            className="nws-hub-section"
            data-testid="news-source-scorecard"
          >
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
                  <span>{t("Action")}</span>
                </div>
                {scorecards.slice(0, 20).map((sc) => {
                  const liveSrc = sourceById.get(sc.sourceId);
                  return (
                    <div key={sc.sourceId} className="f-row nws-scorecard-row">
                      <span className="nws-scorecard-name">
                        {sc.sourceName}
                      </span>
                      <span className="f-mono">{sc.lane}</span>
                      <span className="f-mono">{sc.itemsIngested}</span>
                      <strong className="f-mono">{sc.firstToBreakCount}</strong>
                      <span className="f-mono">{`${sc.medianLagSec.toFixed(0)}s`}</span>
                      <span className="f-mono">{`${Math.round(sc.corroborationRate * 100)}%`}</span>
                      {liveSrc ? (
                        <button
                          type="button"
                          className="secondary"
                          disabled={busy}
                          onClick={() =>
                            void onToggleSingleSource(
                              liveSrc.id,
                              !liveSrc.enabled,
                            )
                          }
                        >
                          {liveSrc.enabled ? t("Mute") : t("Enable")}
                        </button>
                      ) : (
                        <span className="f-mono">—</span>
                      )}
                    </div>
                  );
                })}
              </div>
            ) : (
              <p className="subtle">
                {t(
                  "Sync feeds to populate empirical source lag and corroboration metrics.",
                )}
              </p>
            )}
          </section>
        </>
      )}
    </div>
  );
}
