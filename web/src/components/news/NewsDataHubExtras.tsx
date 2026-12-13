import "../../pages/NewsWorkspace.css";
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import {
  Activity,
  ArrowRight,
  CircleHelp,
  ExternalLink,
  Radio,
  RefreshCw,
  ShieldCheck,
  Sparkles,
} from "../../icons";
import { useAIConnection } from "../../ai-connection";
import { useUI } from "../../ui-preferences";
import {
  notifyDataPluginsChanged,
  type DataPluginView,
} from "../../data-plugins";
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
  NEWS_TRANSLATE_LANGUAGES,
  retryIntelSource,
  saveIntelSource,
  saveTriageConfig,
  saveXListConfig,
  syncIntelSources,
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
import { getApiProviderGuide } from "../shared/api-provider-guides";

type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export interface NewsDataHubExtrasProps {
  core: CoreRequestOnly;
  t: (key: string) => string;
  onPacksChanged?: () => void;
  onManageAIProviders?: () => void;
  newsApiPlugins?: DataPluginView[];
  onTestPlugin?: (pluginId: string) => Promise<DataPluginView | null>;
  onSavePluginKey?: (
    pluginId: string,
    patch: {
      enabled?: boolean;
      dataFeedEnabled?: boolean;
      endpoint?: string;
      apiKey?: string;
      apiSecret?: string;
    },
  ) => Promise<void>;
  macroQuotasSlot?: ReactNode;
}

type MacroHubTab = "packs" | "directory" | "ai" | "health";

function formatRetryIn(
  nextRetryAt: number | undefined,
  nowSec: number,
): string {
  if (!nextRetryAt || nextRetryAt <= nowSec) return "soon";
  const diff = nextRetryAt - nowSec;
  if (diff < 60) return `${diff}s`;
  const mins = Math.ceil(diff / 60);
  if (mins < 60) return `${mins}m`;
  return `${Math.round(mins / 60)}h`;
}

function formatLagSeconds(sec: number): string {
  const s = Math.round(sec);
  if (s <= 0) return "—";
  if (s < 60) return `${s}s`;
  const mins = Math.floor(s / 60);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
}

export function NewsDataHubExtras({
  core,
  t,
  onPacksChanged,
  onManageAIProviders,
  newsApiPlugins = [],
  onTestPlugin,
  onSavePluginKey,
  macroQuotasSlot,
}: NewsDataHubExtrasProps) {
  const { language: uiLanguage } = useUI();
  const aiConn = useAIConnection();
  const connectedAIAccounts = useMemo(() => {
    const view = aiConn.view;
    if (!view) return [];
    const list =
      view.connections && view.connections.length > 0
        ? view.connections
        : view.ref
          ? [view]
          : [];
    return list.filter((c) => Boolean(c.ref && !c.disabled));
  }, [aiConn.view]);
  const [macroTab, setMacroTab] = useState<MacroHubTab>("packs");
  const [activeSearch, setActiveSearch] = useState("");
  const [expandedApiId, setExpandedApiId] = useState<string>("");
  const [apiDraftKeys, setApiDraftKeys] = useState<Record<string, string>>({});
  const [apiDraftSecrets, setApiDraftSecrets] = useState<
    Record<string, string>
  >({});
  const [apiDraftEndpoints, setApiDraftEndpoints] = useState<
    Record<string, string>
  >({});
  const [retryingId, setRetryingId] = useState<string>("");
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
  const [dirTier, setDirTier] = useState("");
  const [dirEnabledOnly, setDirEnabledOnly] = useState(false);
  const [dirLimit, setDirLimit] = useState(40);
  const [directory, setDirectory] = useState<DirectoryResponse | null>(null);
  const [dirBusy, setDirBusy] = useState(false);
  const [probeBusy, setProbeBusy] = useState<string>("");
  const [probeResults, setProbeResults] = useState<
    Record<string, IntelConnectorTestResult>
  >({});

  const [busy, setBusy] = useState(false);
  const [syncingNow, setSyncingNow] = useState(false);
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
        tier: dirTier ? Number.parseInt(dirTier, 10) : undefined,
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
    dirTier,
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
      const payload: Stage2TriageConfig = {
        ...triageCfg,
        localEnabled: false,
        localEndpoint: "",
        localModel: "",
      };
      const saved = await saveTriageConfig(core, payload);
      setTriageCfg(saved);
      notifyDataPluginsChanged();
      setStatusMsg(t("News AI settings saved"));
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
    extra?: {
      channel?: string;
      endpoint?: string;
      model?: string;
      accountRef?: string;
      provider?: string;
    },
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
      setStatusMsg(`${t("Pinned curated X accounts")}: ${pins.length}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load X catalog"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onRetrySource(sourceId: string) {
    setRetryingId(sourceId);
    setError("");
    setStatusMsg("");
    try {
      const res = await retryIntelSource(core, sourceId);
      setAllSources((prev) =>
        prev.map((s) => (s.id === sourceId ? res.source : s)),
      );
      if (res.source.lastError) {
        setError(`${res.source.name}: ${res.source.lastError}`);
      } else {
        setStatusMsg(`${res.source.name}: ${t("Healthy")}`);
      }
      onPacksChanged?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Retry failed"));
    } finally {
      setRetryingId("");
    }
  }

  async function onMuteNoisySources() {
    const noisyEnabled = scorecards
      .filter((sc) => sc.grade === "Noise")
      .map((sc) => sourceById.get(sc.sourceId))
      .filter((s): s is IntelSource => Boolean(s && s.enabled));
    if (noisyEnabled.length === 0) return;
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      for (const src of noisyEnabled) {
        await toggleIntelSource(core, src.id, false);
      }
      notifyDataPluginsChanged();
      onPacksChanged?.();
      await loadAll();
      setStatusMsg(`${t("Muted noisy sources")}: ${noisyEnabled.length}`);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to update source"),
      );
    } finally {
      setBusy(false);
    }
  }

  const nowSec = Math.floor(Date.now() / 1000);
  const tgSources = allSources.filter((s) => s.kind === "telegram_channel");
  const sourceById = new Map(allSources.map((s) => [s.id, s]));
  const activeSources = allSources.filter((s) => s.enabled);
  const coolingSources = activeSources.filter(
    (s) => s.healthState === "cooldown",
  );
  const erroredSources = activeSources.filter(
    (s) =>
      s.healthState === "error" ||
      (!s.healthState && Boolean(s.lastError && s.lastError.trim())),
  );
  const healthyActiveCount =
    activeSources.length - erroredSources.length - coolingSources.length;
  const totalIngestedItems = useMemo(
    () => scorecards.reduce((sum, sc) => sum + (sc.itemsIngested || 0), 0),
    [scorecards],
  );
  const medianNewsLagSec = useMemo(() => {
    const lags = scorecards
      .map((sc) => sc.medianLagSec)
      .filter((v) => Number.isFinite(v) && v > 0)
      .sort((a, b) => a - b);
    if (lags.length === 0) return 0;
    return lags[Math.floor(lags.length / 2)];
  }, [scorecards]);
  const latestSyncAt = useMemo(
    () =>
      activeSources.reduce((mx, src) => Math.max(mx, src.lastSyncAt || 0), 0),
    [activeSources],
  );
  async function onSyncNewsNow() {
    setSyncingNow(true);
    setError("");
    setStatusMsg("");
    try {
      await syncIntelSources(core);
      notifyDataPluginsChanged();
      onPacksChanged?.();
      await loadAll();
      setStatusMsg(t("Synced"));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load news settings"),
      );
    } finally {
      setSyncingNow(false);
    }
  }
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
        className="data-telemetry-card nws-telemetry-card"
        data-testid="news-fetch-telemetry-card"
      >
        <div className="data-telemetry-head">
          <span className="nws-api-name-row">
            <Activity size={13} aria-hidden="true" />
            <strong>{t("Live News Fetch & Health")}</strong>
          </span>
          <div className="nws-telemetry-head-right">
            <span className="mono subtle">
              {latestSyncAt > 0
                ? `${Math.max(1, Math.round((nowSec - latestSyncAt) / 60))}m`
                : "—"}
            </span>
            <button
              type="button"
              className="secondary"
              data-testid="news-telemetry-sync-btn"
              disabled={busy || syncingNow}
              onClick={() => void onSyncNewsNow()}
            >
              <RefreshCw
                size={12}
                className={syncingNow ? "spin" : undefined}
                aria-hidden="true"
              />
              <span>{t("Sync now")}</span>
            </button>
          </div>
        </div>
        <div className="data-telemetry-grid">
          <div className="data-telemetry-cell">
            <span className="subtle">{t("Active Feeds")}</span>
            <strong className="mono">
              {`${activeSources.length} / ${allSources.length}`}
            </strong>
          </div>
          <div className="data-telemetry-cell">
            <span className="subtle">{t("Healthy")}</span>
            <strong className="mono wt-pos">{healthyActiveCount}</strong>
          </div>
          <div className="data-telemetry-cell">
            <span className="subtle">{t("Cooling / Errors")}</span>
            <strong
              className={`mono ${erroredSources.length > 0 ? "wt-neg" : ""}`}
            >
              {`${coolingSources.length} / ${erroredSources.length}`}
            </strong>
          </div>
          <div className="data-telemetry-cell">
            <span className="subtle">{t("Items / Median Lag")}</span>
            <strong className="mono">
              {`${totalIngestedItems.toLocaleString()} · ${formatLagSeconds(medianNewsLagSec)}`}
            </strong>
          </div>
        </div>
      </div>

      <div
        className="nws-macro-subtabs"
        role="tablist"
        data-testid="macro-hub-tabs"
        aria-label={t("News")}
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
                  const isCooling = src.healthState === "cooldown";
                  const hasErr =
                    src.healthState === "error" ||
                    (!src.healthState &&
                      Boolean(src.lastError && src.lastError.trim()));
                  return (
                    <div key={src.id} className="nws-catalog-row">
                      <div className="nws-catalog-info">
                        <span className="nws-active-feed-name">
                          <span
                            className="cli-status-dot"
                            data-state={
                              hasErr ? "error" : isCooling ? "warn" : "ready"
                            }
                            title={
                              hasErr || isCooling ? src.lastError : t("Healthy")
                            }
                            aria-hidden="true"
                          />
                          <strong className="nws-scorecard-name">
                            {src.name}
                          </strong>
                        </span>
                        <span className="f-mono nws-pill-count">
                          {`${(src.category || "news").toUpperCase()} · ${(src.region || "global").toUpperCase()}${
                            isCooling
                              ? ` · ${t("Cooling down")} (${formatRetryIn(src.nextRetryAt, nowSec)})`
                              : hasErr
                                ? ` · ${src.lastError!.slice(0, 60)}`
                                : ""
                          }`}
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
          {triageCfg &&
            (() => {
              const defaultAccount = connectedAIAccounts[0];
              const selectedRef =
                triageCfg.providerAccountRef &&
                connectedAIAccounts.some(
                  (a) => a.ref === triageCfg.providerAccountRef,
                )
                  ? triageCfg.providerAccountRef
                  : "";
              const activeAccount = selectedRef
                ? connectedAIAccounts.find((a) => a.ref === selectedRef)
                : defaultAccount;
              const hasAIProvider = connectedAIAccounts.length > 0;
              const isLocalSelected = Boolean(
                activeAccount &&
                (activeAccount.provider === "local" ||
                  activeAccount.authMethod === "local"),
              );
              const modelOptions = (aiConn.view?.catalog?.models ?? []).filter(
                (m) =>
                  !activeAccount ||
                  m.connectionRef === activeAccount.ref ||
                  m.provider === activeAccount.provider,
              );
              const activeProbe = probeResults.ai_provider;
              return (
                <form
                  className="nws-hub-section"
                  onSubmit={(e) => void onSaveTriage(e)}
                  data-testid="news-stage2-triage-form"
                >
                  <div className="settings-modal-row">
                    <strong className="nws-hub-title">
                      <Sparkles size={13} aria-hidden="true" />
                      <span>{t("News AI & Translation")}</span>
                      <span
                        className="wt-help-ico"
                        data-tooltip={t(
                          "Uses any provider you connect in AI Providers (cloud or local) for optional breaking-news thesis analysis and cached headline translation.",
                        )}
                        title={t(
                          "Uses any provider you connect in AI Providers (cloud or local) for optional breaking-news thesis analysis and cached headline translation.",
                        )}
                      >
                        <CircleHelp size={12} aria-hidden="true" />
                      </span>
                    </strong>
                    <div className="nws-unified-api-actions">
                      {onManageAIProviders && (
                        <button
                          type="button"
                          className="nws-ai-manage-link"
                          data-testid="manage-ai-providers-link"
                          onClick={onManageAIProviders}
                        >
                          <span>{t("Manage AI Providers")}</span>
                          <ArrowRight size={11} aria-hidden="true" />
                        </button>
                      )}
                      <ToggleSwitch
                        checked={triageCfg.enabled}
                        label={t("Enable AI News Triage")}
                        hideLabel
                        onChange={(checked) =>
                          setTriageCfg({ ...triageCfg, enabled: checked })
                        }
                      />
                    </div>
                  </div>
                  <div className="nws-hub-form-row">
                    <label className="nws-hub-field">
                      <span>{t("AI Provider")}</span>
                      <select
                        data-testid="news-ai-provider-select"
                        value={selectedRef}
                        disabled={!hasAIProvider}
                        onChange={(e) => {
                          const val = e.target.value;
                          const acct = connectedAIAccounts.find(
                            (a) => a.ref === val,
                          );
                          setTriageCfg({
                            ...triageCfg,
                            providerAccountRef: val,
                            provider: acct?.provider || "",
                            model: acct?.model || "",
                            localEnabled: false,
                            localEndpoint: "",
                            localModel: "",
                          });
                        }}
                      >
                        {!hasAIProvider ? (
                          <option value="">
                            {t("None connected (built-in $0 scorer)")}
                          </option>
                        ) : (
                          <>
                            <option value="">
                              {`${t("Default AI Provider")} (${defaultAccount.name || defaultAccount.provider || "AI"})`}
                            </option>
                            {connectedAIAccounts.map((acct) => {
                              const isLocal =
                                acct.provider === "local" ||
                                acct.authMethod === "local";
                              const costTag = isLocal
                                ? "$0 Local"
                                : acct.provider || "AI";
                              const lockTag = acct.locked
                                ? ` · ${t("Locked")}`
                                : "";
                              return (
                                <option key={acct.ref} value={acct.ref}>
                                  {`${acct.name || acct.provider || "AI"} (${costTag}${lockTag})`}
                                </option>
                              );
                            })}
                          </>
                        )}
                      </select>
                    </label>
                    {hasAIProvider && (
                      <label className="nws-hub-field">
                        <span>{t("Model")}</span>
                        <input
                          type="text"
                          list="news-ai-model-options"
                          value={triageCfg.model ?? ""}
                          placeholder={
                            activeAccount?.model || t("Provider default")
                          }
                          onChange={(e) =>
                            setTriageCfg({
                              ...triageCfg,
                              model: e.target.value,
                            })
                          }
                        />
                        {modelOptions.length > 0 && (
                          <datalist id="news-ai-model-options">
                            {modelOptions.slice(0, 24).map((m) => (
                              <option key={m.id} value={m.id} />
                            ))}
                          </datalist>
                        )}
                      </label>
                    )}
                    <button type="submit" className="primary" disabled={busy}>
                      {t("Save")}
                    </button>
                    {hasAIProvider && (
                      <button
                        type="button"
                        className="secondary"
                        data-testid="test-news-ai-provider-btn"
                        disabled={busy || probeBusy === "ai_provider"}
                        onClick={() =>
                          void onTestConnector("ai_provider", {
                            accountRef: selectedRef || activeAccount?.ref || "",
                            provider: activeAccount?.provider,
                            model:
                              triageCfg.model || activeAccount?.model || "",
                          })
                        }
                      >
                        {probeBusy === "ai_provider"
                          ? t("Testing…")
                          : t("Test")}
                      </button>
                    )}
                  </div>
                  <div className="nws-hub-form-row">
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
                        data-testid="news-auto-translate-toggle"
                        checked={Boolean(triageCfg.autoTranslate)}
                        onChange={(e) =>
                          setTriageCfg({
                            ...triageCfg,
                            autoTranslate: e.target.checked,
                            translateTargetLang:
                              triageCfg.translateTargetLang ||
                              uiLanguage ||
                              "en",
                          })
                        }
                      />
                      <span>{t("Auto-translate headlines")}</span>
                    </label>
                    <label className="nws-hub-field nws-hub-field-sm">
                      <span>{t("Translate to")}</span>
                      <select
                        data-testid="news-translate-lang-select"
                        value={
                          triageCfg.translateTargetLang || uiLanguage || "en"
                        }
                        onChange={(e) =>
                          setTriageCfg({
                            ...triageCfg,
                            translateTargetLang: e.target.value,
                          })
                        }
                      >
                        {NEWS_TRANSLATE_LANGUAGES.map((opt) => (
                          <option key={opt.code} value={opt.code}>
                            {opt.label}
                          </option>
                        ))}
                      </select>
                    </label>
                    {isLocalSelected && (
                      <>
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
                        {triageCfg.escalateToCloud && (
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
                        )}
                      </>
                    )}
                  </div>
                  {!hasAIProvider && onManageAIProviders && (
                    <div className="nws-ai-empty-hint">
                      <span className="subtle">
                        {t(
                          "No AI provider connected yet. Using built-in $0 scorer. Connect any provider in AI Providers for news analysis and translation.",
                        )}
                      </span>
                      <button
                        type="button"
                        className="secondary"
                        onClick={onManageAIProviders}
                      >
                        {t("Connect AI Provider")}
                      </button>
                    </div>
                  )}
                  {activeProbe && (
                    <p
                      className={`nws-diag-status f-mono ${activeProbe.ok ? "is-ok" : "is-err"}`}
                      data-testid="probe-result-ai_provider"
                    >
                      {activeProbe.ok
                        ? `${activeProbe.detail || t("OK")} · ${activeProbe.latencyMs}ms`
                        : `${activeProbe.error || t("Failed")} · ${activeProbe.latencyMs}ms`}
                    </p>
                  )}
                </form>
              );
            })()}

          {/* Unified News & Data APIs (X + Finnhub + CryptoPanic + TradingEconomics + Alpaca) */}
          <section
            className="nws-hub-section"
            data-testid="news-unified-apis-card"
          >
            <div className="settings-modal-row">
              <strong className="nws-hub-title">
                <ShieldCheck size={13} aria-hidden="true" />
                <span>{t("News & Data APIs")}</span>
              </strong>
              <span className="f-mono nws-pill-count">
                {t("Optional API keys")}
              </span>
            </div>

            <div className="nws-unified-api-list">
              {/* Row 1: X (Twitter) API v2 Single-List */}
              {(() => {
                const guide = getApiProviderGuide("x_list");
                const isOpen = expandedApiId === "x_list";
                const probe = probeResults.x_list;
                const configured = Boolean(
                  xStatus?.hasBearerToken && xStatus?.listId,
                );
                return (
                  <div
                    className="nws-unified-api-row"
                    data-testid="news-xlist-form"
                  >
                    <div className="nws-unified-api-head">
                      <div className="nws-catalog-info">
                        <span className="nws-api-name-row">
                          <span
                            className="cli-status-dot"
                            data-state={configured ? "ready" : "disabled"}
                            aria-hidden="true"
                          />
                          <strong>{t("X (Twitter) List")}</strong>
                          {guide && (
                            <span
                              className="wt-help-ico"
                              data-tooltip={t(guide.help)}
                              title={t(guide.help)}
                              aria-label={t(guide.help)}
                            >
                              <CircleHelp size={12} aria-hidden="true" />
                            </span>
                          )}
                          {guide && (
                            <a
                              className="nws-api-key-link"
                              href={guide.docsUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                            >
                              <span>{t("Get API key")}</span>
                              <ExternalLink size={10} aria-hidden="true" />
                            </a>
                          )}
                        </span>
                        <span className="nws-api-meta-line">
                          {guide?.capabilities &&
                            guide.capabilities.length > 0 && (
                              <span className="nws-api-cap-chips">
                                {guide.capabilities.map((cap) => (
                                  <span
                                    key={cap}
                                    className="nws-api-cap-chip f-mono"
                                  >
                                    {t(cap)}
                                  </span>
                                ))}
                              </span>
                            )}
                          <span className="f-mono nws-pill-count">
                            {configured && xStatus
                              ? `${xStatus.budget.dailySettled}/${xStatus.budget.dailyLimit}d · ${xStatus.budget.monthlySettled}/${xStatus.budget.monthlyLimit}m · $${(xStatus.budget.monthlyCostMicroUsd / 1_000_000).toFixed(2)}`
                              : t("Optional key")}
                          </span>
                        </span>
                      </div>
                      <div className="nws-unified-api-actions">
                        <button
                          type="button"
                          className="secondary"
                          data-testid="test-connector-x_list"
                          disabled={busy || probeBusy === "x_list"}
                          onClick={() => void onTestConnector("x_list")}
                        >
                          {probeBusy === "x_list" ? t("Testing…") : t("Test")}
                        </button>
                        <button
                          type="button"
                          className="secondary"
                          data-testid="configure-api-x_list"
                          onClick={() =>
                            setExpandedApiId(isOpen ? "" : "x_list")
                          }
                        >
                          {isOpen ? t("Close") : t("Configure")}
                        </button>
                      </div>
                    </div>
                    {probe && (
                      <span
                        className={`nws-diag-status f-mono ${probe.ok ? "is-ok" : "is-err"}`}
                        data-testid="probe-result-x_list"
                      >
                        {probe.ok
                          ? `${probe.detail || t("OK")} · ${probe.latencyMs}ms`
                          : probe.error || t("Failed")}
                      </span>
                    )}
                    {isOpen && (
                      <form
                        className="nws-unified-api-body"
                        onSubmit={(e) => void onSaveXList(e)}
                      >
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
                              placeholder={
                                xStatus?.hasBearerToken ? "••••••••" : "AAAA..."
                              }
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
                          <button
                            type="submit"
                            className="primary"
                            disabled={busy}
                          >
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
                            data-testid="load-curated-x-pins-btn"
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
                    )}
                  </div>
                );
              })()}

              {/* Institutional Free & Optional BYOK Macro/News APIs */}
              {newsApiPlugins.map((pl) => {
                const guide = getApiProviderGuide(pl.id);
                const isFreePublic = guide?.tier === "Free";
                const isOpen = expandedApiId === pl.id;
                const probeTarget = (
                  pl.id === "finnhub" ||
                  pl.id === "cryptopanic" ||
                  pl.id === "alpaca" ||
                  pl.id === "marketaux" ||
                  pl.id === "fmp" ||
                  pl.id === "twelvedata" ||
                  pl.id === "massive"
                    ? pl.id
                    : null
                ) as IntelConnectorTarget | null;
                const probe = probeTarget
                  ? probeResults[probeTarget]
                  : undefined;
                const draftKey = apiDraftKeys[pl.id] ?? "";
                const draftSecret = apiDraftSecrets[pl.id] ?? "";
                const draftEp = apiDraftEndpoints[pl.id] ?? pl.endpoint ?? "";
                return (
                  <div
                    key={pl.id}
                    className="nws-unified-api-row"
                    data-testid={`news-api-row-${pl.id}`}
                  >
                    <div className="nws-unified-api-head">
                      <div className="nws-catalog-info">
                        <span className="nws-api-name-row">
                          <span
                            className="cli-status-dot"
                            data-state={
                              isFreePublic
                                ? pl.enabled
                                  ? pl.lastStatus === "error"
                                    ? "error"
                                    : "ready"
                                  : "disabled"
                                : pl.enabled && pl.hasApiKey
                                  ? "ready"
                                  : pl.hasApiKey
                                    ? "warn"
                                    : "disabled"
                            }
                            aria-hidden="true"
                          />
                          <strong>{pl.name}</strong>
                          {guide && (
                            <span
                              className="wt-help-ico"
                              data-tooltip={t(guide.help)}
                              title={t(guide.help)}
                              aria-label={t(guide.help)}
                            >
                              <CircleHelp size={12} aria-hidden="true" />
                            </span>
                          )}
                          {guide && (
                            <a
                              className="nws-api-key-link"
                              href={guide.docsUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                            >
                              <span>
                                {isFreePublic ? t("Docs") : t("Get API key")}
                              </span>
                              <ExternalLink size={10} aria-hidden="true" />
                            </a>
                          )}
                        </span>
                        <span className="nws-api-meta-line">
                          {guide?.capabilities &&
                            guide.capabilities.length > 0 && (
                              <span className="nws-api-cap-chips">
                                {guide.capabilities.map((cap) => (
                                  <span
                                    key={cap}
                                    className="nws-api-cap-chip f-mono"
                                  >
                                    {t(cap)}
                                  </span>
                                ))}
                              </span>
                            )}
                          <span className="f-mono nws-pill-count">
                            {isFreePublic
                              ? `${t("Free · Public")}${pl.enabled ? ` · ${t("Active")}` : ` · ${t("Disabled")}`}${pl.lastLatencyMs ? ` · ${pl.lastLatencyMs}ms` : ""}`
                              : pl.hasApiKey
                                ? `${t("Saved")} (${pl.maskedApiKey || "••••"})${pl.enabled ? ` · ${t("Active")}` : ""}`
                                : `${t("Optional key")}${guide ? ` · ${t(guide.tier)}` : ""}`}
                          </span>
                        </span>
                      </div>
                      <div className="nws-unified-api-actions">
                        {probeTarget ? (
                          <button
                            type="button"
                            className="secondary"
                            data-testid={`test-connector-${probeTarget}`}
                            disabled={busy || probeBusy === probeTarget}
                            onClick={() => void onTestConnector(probeTarget)}
                          >
                            {probeBusy === probeTarget
                              ? t("Testing…")
                              : t("Test")}
                          </button>
                        ) : isFreePublic && onTestPlugin ? (
                          <button
                            type="button"
                            className="secondary"
                            data-testid={`test-plugin-${pl.id}`}
                            disabled={busy || probeBusy === pl.id}
                            onClick={() => {
                              setProbeBusy(pl.id);
                              setError("");
                              void onTestPlugin(pl.id)
                                .then((res) => {
                                  if (res) {
                                    setStatusMsg(
                                      res.lastStatus === "ready"
                                        ? `${pl.name}: ${t("OK")} (${res.lastLatencyMs ?? 0}ms)`
                                        : `${pl.name}: ${res.lastError || t("Error")}`,
                                    );
                                  }
                                })
                                .catch((err) =>
                                  setError(
                                    err instanceof Error
                                      ? err.message
                                      : t("Probe failed"),
                                  ),
                                )
                                .finally(() => setProbeBusy(""));
                            }}
                          >
                            {probeBusy === pl.id ? t("Testing…") : t("Test")}
                          </button>
                        ) : null}
                        {isFreePublic && onSavePluginKey ? (
                          <ToggleSwitch
                            checked={pl.enabled}
                            disabled={busy}
                            hideLabel
                            label={`${t("Enable")} ${pl.name}`}
                            onChange={(checked) => {
                              void onSavePluginKey(pl.id, {
                                enabled: checked,
                                dataFeedEnabled: checked,
                              });
                            }}
                          />
                        ) : (
                          <button
                            type="button"
                            className="secondary"
                            data-testid={`configure-api-${pl.id}`}
                            onClick={() =>
                              setExpandedApiId(isOpen ? "" : pl.id)
                            }
                          >
                            {isOpen ? t("Close") : t("Configure")}
                          </button>
                        )}
                      </div>
                    </div>
                    {probe && (
                      <span
                        className={`nws-diag-status f-mono ${probe.ok ? "is-ok" : "is-err"}`}
                        data-testid={`probe-result-${probeTarget}`}
                      >
                        {probe.ok
                          ? `${probe.detail || t("OK")} · ${probe.latencyMs}ms`
                          : probe.error || t("Failed")}
                      </span>
                    )}
                    {isOpen && onSavePluginKey && (
                      <form
                        className="nws-unified-api-body"
                        onSubmit={(e) => {
                          e.preventDefault();
                          void (async () => {
                            setBusy(true);
                            setError("");
                            setStatusMsg("");
                            try {
                              await onSavePluginKey(pl.id, {
                                enabled: true,
                                dataFeedEnabled: true,
                                endpoint: draftEp.trim() || pl.endpoint,
                                ...(draftKey.trim()
                                  ? { apiKey: draftKey.trim() }
                                  : {}),
                                ...(pl.id === "alpaca" && draftSecret.trim()
                                  ? { apiSecret: draftSecret.trim() }
                                  : {}),
                              });
                              setApiDraftKeys((prev) => ({
                                ...prev,
                                [pl.id]: "",
                              }));
                              setApiDraftSecrets((prev) => ({
                                ...prev,
                                [pl.id]: "",
                              }));
                              setStatusMsg(`${pl.name}: ${t("Saved")}`);
                            } catch (err) {
                              setError(
                                err instanceof Error
                                  ? err.message
                                  : t("Save failed"),
                              );
                            } finally {
                              setBusy(false);
                            }
                          })();
                        }}
                      >
                        <div className="nws-hub-form-row">
                          <label className="nws-hub-field">
                            <span>{t("API key")}</span>
                            <input
                              type="password"
                              autoComplete="off"
                              value={draftKey}
                              placeholder={
                                pl.hasApiKey
                                  ? pl.maskedApiKey || "••••••••"
                                  : t("Enter API key")
                              }
                              onChange={(e) =>
                                setApiDraftKeys((prev) => ({
                                  ...prev,
                                  [pl.id]: e.target.value,
                                }))
                              }
                            />
                          </label>
                          {pl.id === "alpaca" && (
                            <label className="nws-hub-field">
                              <span>{t("API Secret")}</span>
                              <input
                                type="password"
                                autoComplete="off"
                                value={draftSecret}
                                placeholder={
                                  pl.hasApiSecret
                                    ? "••••••••"
                                    : t("Enter API secret")
                                }
                                onChange={(e) =>
                                  setApiDraftSecrets((prev) => ({
                                    ...prev,
                                    [pl.id]: e.target.value,
                                  }))
                                }
                              />
                            </label>
                          )}
                          <label className="nws-hub-field">
                            <span>{t("Endpoint")}</span>
                            <input
                              type="text"
                              value={draftEp}
                              placeholder="https://..."
                              onChange={(e) =>
                                setApiDraftEndpoints((prev) => ({
                                  ...prev,
                                  [pl.id]: e.target.value,
                                }))
                              }
                            />
                          </label>
                          <button
                            type="submit"
                            className="primary"
                            disabled={busy}
                          >
                            {t("Save")}
                          </button>
                          {pl.enabled && (
                            <button
                              type="button"
                              className="secondary"
                              disabled={busy}
                              onClick={() =>
                                void onSavePluginKey(pl.id, {
                                  enabled: false,
                                  dataFeedEnabled: false,
                                })
                              }
                            >
                              {t("Disable")}
                            </button>
                          )}
                        </div>
                      </form>
                    )}
                  </div>
                );
              })}
            </div>
          </section>
          {macroQuotasSlot}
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
            <label className="nws-hub-field nws-hub-field-sm">
              <span>{t("Tier")}</span>
              <select
                data-testid="dir-filter-tier"
                value={dirTier}
                onChange={(e) => {
                  setDirTier(e.target.value);
                  setDirLimit(40);
                }}
              >
                <option value="">{t("All tiers")}</option>
                <option value="1">{t("Tier 1 Wires")}</option>
                <option value="2">{t("Tier 2 Established")}</option>
                <option value="3">{t("Tier 3 Specialty")}</option>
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
                      {`${item.lang.toUpperCase()} · ${item.topic} · ${item.region.toUpperCase()} · T${item.tier || 2} · ${item.method === "telegram" ? "TG" : item.method === "google_news" ? "GN" : "RSS"}`}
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
              className={`nws-health-kpi ${coolingSources.length > 0 ? "is-warn" : ""}`}
            >
              <span>{t("Cooling down")}</span>
              <strong>{coolingSources.length}</strong>
            </div>
            <div
              className={`nws-health-kpi ${erroredSources.length > 0 ? "is-err" : ""}`}
            >
              <span>{t("Errors")}</span>
              <strong>{erroredSources.length}</strong>
            </div>
          </div>

          {coolingSources.length > 0 && (
            <section
              className="nws-hub-section"
              data-testid="news-cooling-feeds"
            >
              <div className="settings-modal-row">
                <strong className="nws-hub-title">
                  <span>{t("Self-healing cooldown")}</span>
                </strong>
                <span className="f-mono nws-pill-count">
                  {coolingSources.length}
                </span>
              </div>
              <div className="nws-active-feeds-scroll">
                {coolingSources.map((src) => (
                  <div key={src.id} className="nws-catalog-row">
                    <div className="nws-catalog-info">
                      <strong className="nws-scorecard-name">{src.name}</strong>
                      <span className="f-mono nws-diag-status is-warn">
                        {`${t("Retrying in")} ${formatRetryIn(src.nextRetryAt, nowSec)} · ${src.lastError}`}
                      </span>
                    </div>
                    <div className="nws-unified-api-actions">
                      <button
                        type="button"
                        className="secondary"
                        disabled={busy || retryingId === src.id}
                        onClick={() => void onRetrySource(src.id)}
                      >
                        {retryingId === src.id ? t("Retrying…") : t("Retry")}
                      </button>
                      <button
                        type="button"
                        className="secondary"
                        disabled={busy}
                        onClick={() => void onToggleSingleSource(src.id, false)}
                      >
                        {t("Mute")}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </section>
          )}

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
                    <div className="nws-unified-api-actions">
                      <button
                        type="button"
                        className="secondary"
                        disabled={busy || retryingId === src.id}
                        onClick={() => void onRetrySource(src.id)}
                      >
                        {retryingId === src.id ? t("Retrying…") : t("Retry")}
                      </button>
                      <button
                        type="button"
                        className="secondary"
                        disabled={busy}
                        onClick={() => void onToggleSingleSource(src.id, false)}
                      >
                        {t("Mute")}
                      </button>
                    </div>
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
                <span
                  className="wt-help-ico"
                  data-tooltip={t(
                    "Ranks each feed by speed (first to break), cross-publisher corroboration, and noise rate so you can mute noisy wires in one click.",
                  )}
                  title={t(
                    "Ranks each feed by speed (first to break), cross-publisher corroboration, and noise rate so you can mute noisy wires in one click.",
                  )}
                >
                  <CircleHelp size={12} aria-hidden="true" />
                </span>
              </strong>
              <div className="nws-unified-api-actions">
                {scorecards.some((sc) => {
                  const s = sourceById.get(sc.sourceId);
                  return sc.grade === "Noise" && Boolean(s?.enabled);
                }) && (
                  <button
                    type="button"
                    className="secondary"
                    data-testid="mute-noisy-sources-btn"
                    disabled={busy}
                    onClick={() => void onMuteNoisySources()}
                  >
                    {t("Mute noisy")}
                  </button>
                )}
                <span className="f-mono nws-pill-count">
                  {scorecards.length}
                </span>
              </div>
            </div>
            {scorecards.length > 0 ? (
              <div className="nws-scorecard-table f-table">
                <div className="f-row nws-scorecard-head f-mono">
                  <span>{t("Source")}</span>
                  <span>{t("Grade")}</span>
                  <span>{t("Lane")}</span>
                  <span>{t("Items")}</span>
                  <span>{t("First")}</span>
                  <span>{t("Median Lag")}</span>
                  <span>{t("Corrob")}</span>
                  <span>{t("Action")}</span>
                </div>
                {scorecards.slice(0, 20).map((sc) => {
                  const liveSrc = sourceById.get(sc.sourceId);
                  const grade = sc.grade || "C";
                  return (
                    <div key={sc.sourceId} className="f-row nws-scorecard-row">
                      <span className="nws-scorecard-name">
                        {sc.sourceName}
                      </span>
                      <span
                        className="f-mono nws-grade-badge"
                        data-grade={grade}
                      >
                        {grade === "Noise" ? t("Noise") : grade}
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
