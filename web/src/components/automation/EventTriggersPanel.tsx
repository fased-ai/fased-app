import { useCallback, useEffect, useRef, useState } from "react";
import {
  automationStateLabel,
  deleteEventTrigger,
  evaluateAutomationNow,
  getAutomationState,
  listEventTriggers,
  listNotifications,
  markNotificationsRead,
  saveEventTrigger,
  setAutomationState,
  slugifyTriggerId,
  summarizeTriggerCondition,
  testEventTrigger,
  TRIGGER_DRAFT_KEY,
  type AutomationControlState,
  type EventTrigger,
  type NotificationItem,
  type NotificationSeverity,
  type TriggerActionType,
  type TriggerComparator,
  type TriggerDraftSeed,
  type TriggerIndicator,
  type TriggerKind,
} from "../../automation";
import { TriggerEditorModal } from "./TriggerEditorModal";
import { listLabScripts, type LabScript } from "../../quantlab-desk";
import { fetchDrawings, type ChartDrawing } from "../../market-data";
import {
  Bell,
  Pause,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Settings,
  Shield,
  Trash2,
  Zap,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import "./EventTriggersPanel.css";

function triggerKindLabel(kind: TriggerKind | string): string {
  switch (kind) {
    case "news":
      return "News";
    case "price":
      return "Price";
    case "indicator":
      return "Indicator";
    case "drawing_breach":
      return "Chart level";
    case "fasedscript":
      return "Strategy script";
    case "prediction":
      return "Prediction spread";
    case "cron":
      return "Scheduled";
    default:
      return kind;
  }
}

function severityLabel(sev: string): string {
  if (sev === "critical") return "Critical";
  if (sev === "warn") return "Warning";
  return "Info";
}

export function EventTriggersPanel({
  section = "all",
  embedded = false,
  createOpen,
  onCreateOpenChange,
  onStateChange,
}: {
  section?: "triggers" | "alerts" | "all";
  embedded?: boolean;
  createOpen?: boolean;
  onCreateOpenChange?: (open: boolean) => void;
  onStateChange?: (
    state: AutomationControlState | null,
    unreadCount?: number,
  ) => void;
}) {
  const { t } = useUI();
  const { core, streamClient, openSettingsModal, navigate } = useWorkspace();

  const [state, setState] = useState<AutomationControlState | null>(null);
  const [triggers, setTriggers] = useState<EventTrigger[]>([]);
  const [notifications, setNotifications] = useState<NotificationItem[]>([]);
  const [unreadCount, setUnreadCount] = useState(0);
  const [unreadOnly, setUnreadOnly] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [statusMsg, setStatusMsg] = useState("");
  const [internalModalOpen, setInternalModalOpen] = useState(false);
  const [editingId, setEditingId] = useState("");

  const [name, setName] = useState("");
  const [kind, setKind] = useState<TriggerKind>("news");
  const [venue, setVenue] = useState("hyperliquid");
  const [symbol, setSymbol] = useState("BTC");
  const [interval, setInterval] = useState("1h");
  const [indicator, setIndicator] = useState<TriggerIndicator>("rsi_14");
  const [comparator, setComparator] = useState<TriggerComparator>("above");
  const [threshold, setThreshold] = useState("50000");
  const [category, setCategory] = useState("energy");
  const [region, setRegion] = useState("");
  const [ticker, setTicker] = useState("");
  const [minPriorityPct, setMinPriorityPct] = useState("60");
  const [minSpreadPct, setMinSpreadPct] = useState("8");
  const [cronExpr, setCronExpr] = useState("*/15 * * * *");
  const [scriptId, setScriptId] = useState("ema-rsi-trend");
  const [drawingId, setDrawingId] = useState("");
  const [drawings, setDrawings] = useState<ChartDrawing[]>([]);
  const [labScripts, setLabScripts] = useState<LabScript[]>([]);
  const [actionType, setActionType] = useState<TriggerActionType>("notify");
  const [deskMode, setDeskMode] = useState<"shadow" | "paper">("paper");
  const [severity, setSeverity] = useState<NotificationSeverity>("warn");
  const [cooldown, setCooldown] = useState("300");
  const [sendTelegram, setSendTelegram] = useState(true);
  const [sendWebhook, setSendWebhook] = useState(false);

  const resetForm = useCallback(() => {
    setEditingId("");
    setName("");
    setKind("news");
    setVenue("hyperliquid");
    setSymbol("BTC");
    setInterval("1h");
    setIndicator("rsi_14");
    setComparator("above");
    setThreshold("50000");
    setCategory("energy");
    setRegion("");
    setTicker("");
    setMinPriorityPct("60");
    setMinSpreadPct("8");
    setCronExpr("*/15 * * * *");
    setScriptId("ema-rsi-trend");
    setDrawingId("");
    setActionType("notify");
    setDeskMode("paper");
    setSeverity("warn");
    setCooldown("300");
    setSendTelegram(true);
    setSendWebhook(false);
  }, []);

  const modalOpen =
    typeof createOpen === "boolean" ? createOpen : internalModalOpen;
  const setModalOpen = useCallback(
    (open: boolean) => {
      setInternalModalOpen(open);
      onCreateOpenChange?.(open);
      if (!open) resetForm();
    },
    [onCreateOpenChange, resetForm],
  );

  const openEditTrigger = useCallback(
    (tr: EventTrigger) => {
      setEditingId(tr.id);
      setName(tr.name);
      setKind(tr.kind);
      setVenue(tr.condition.venue || "hyperliquid");
      setSymbol(tr.condition.symbol || "BTC");
      setInterval(tr.condition.interval || "1h");
      setIndicator((tr.condition.indicator as TriggerIndicator) || "rsi_14");
      setComparator((tr.condition.comparator as TriggerComparator) || "above");
      setThreshold(
        typeof tr.condition.threshold === "number"
          ? String(tr.condition.threshold)
          : "50000",
      );
      setCategory(tr.condition.category || "");
      setRegion(tr.condition.region || "");
      setTicker(tr.condition.ticker || "");
      setMinPriorityPct(
        typeof tr.condition.minUrgency === "number"
          ? String(Math.round(tr.condition.minUrgency * 100))
          : "60",
      );
      setMinSpreadPct(
        typeof tr.condition.minSpreadPct === "number"
          ? String(tr.condition.minSpreadPct)
          : "8",
      );
      setCronExpr(tr.condition.cronExpr || "*/15 * * * *");
      setScriptId(
        tr.condition.scriptId || tr.action.scriptId || "ema-rsi-trend",
      );
      setDrawingId(tr.condition.drawingId || "");
      setActionType(tr.action.type || "notify");
      setDeskMode(tr.action.deskMode || "paper");
      setSeverity(tr.action.severity || "warn");
      setCooldown(String(tr.cooldownSeconds || 300));
      setSendTelegram(Boolean(tr.action.sendTelegram));
      setSendWebhook(Boolean(tr.action.sendWebhook));
      setModalOpen(true);
    },
    [setModalOpen],
  );

  const onStateChangeRef = useRef(onStateChange);
  onStateChangeRef.current = onStateChange;

  const loadAll = useCallback(async () => {
    if (core.mode !== "ready") return;
    const needTriggers = section !== "alerts";
    try {
      const [st, tr, ntfs, sc] = await Promise.all([
        getAutomationState(core),
        needTriggers ? listEventTriggers(core) : Promise.resolve(null),
        listNotifications(core, {
          unreadOnly,
          limit: section === "triggers" ? 1 : 50,
        }),
        needTriggers
          ? listLabScripts(core).catch(() => ({ scripts: [] }))
          : Promise.resolve(null),
      ]);
      const nextUnread = ntfs.unreadCount ?? 0;
      setState(st);
      if (tr) setTriggers(tr.triggers ?? []);
      if (section !== "triggers") {
        setNotifications(ntfs.notifications ?? []);
      }
      setUnreadCount(nextUnread);
      if (sc) setLabScripts(sc.scripts ?? []);
      onStateChangeRef.current?.(st, nextUnread);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load automation"),
      );
    }
  }, [core.mode, core.request, section, unreadOnly, t]);

  const loadAllRef = useRef(loadAll);
  loadAllRef.current = loadAll;

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  useEffect(() => {
    if (core.mode !== "ready" || kind !== "drawing_breach") return;
    let cancelled = false;
    void fetchDrawings(core, { venue, symbol })
      .then((list) => {
        if (cancelled) return;
        setDrawings(list);
        setDrawingId((prev) => prev || list[0]?.id || "");
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [core.mode, core.request, kind, venue, symbol]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    let timer: number | undefined;
    const unsub = streamClient.subscribe("automation", () => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void loadAllRef.current();
      }, 150);
    });
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      unsub();
    };
  }, [streamClient, core.mode]);

  useEffect(() => {
    if (section === "alerts") return;
    try {
      const raw = sessionStorage.getItem(TRIGGER_DRAFT_KEY);
      if (!raw) return;
      sessionStorage.removeItem(TRIGGER_DRAFT_KEY);
      const seed = JSON.parse(raw) as Partial<TriggerDraftSeed>;
      setEditingId("");
      if (seed.kind) setKind(seed.kind);
      if (seed.name) setName(seed.name);
      if (seed.venue) setVenue(seed.venue);
      if (seed.symbol) setSymbol(seed.symbol);
      if (seed.interval) setInterval(seed.interval);
      if (seed.scriptId) setScriptId(seed.scriptId);
      if (seed.category !== undefined) setCategory(seed.category);
      if (seed.region !== undefined) setRegion(seed.region);
      if (seed.ticker !== undefined) setTicker(seed.ticker);
      if (typeof seed.minUrgency === "number") {
        setMinPriorityPct(String(Math.round(seed.minUrgency * 100)));
      }
      setModalOpen(true);
    } catch {}
  }, [section, setModalOpen]);

  if (core.mode !== "ready") return null;

  async function runStateAction(
    action: "pause" | "resume" | "kill" | "unkill",
  ) {
    if (busy) return;
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const next = await setAutomationState(core, action);
      setState(next);
      onStateChangeRef.current?.(next, unreadCount);
      setStatusMsg(t(automationStateLabel(next)));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to update automation"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveTrigger() {
    if (busy) return;
    const cleanName = name.trim();
    if (!cleanName) {
      setError(t("Trigger name is required"));
      return;
    }
    const id = editingId || slugifyTriggerId(cleanName);
    const cd = Math.max(10, Number(cooldown) || 300);
    const parsedPct = Number(minPriorityPct);
    const urgencyFloat = Number.isFinite(parsedPct)
      ? Math.min(1, Math.max(0, parsedPct / 100))
      : 0.6;

    const condition =
      kind === "news"
        ? {
            category: category.trim(),
            region: region.trim(),
            ticker: ticker.trim().toUpperCase(),
            minUrgency: Number(urgencyFloat.toFixed(2)),
          }
        : kind === "prediction"
          ? { minSpreadPct: Number(minSpreadPct) || 5 }
          : kind === "cron"
            ? { cronExpr: cronExpr.trim() || "*/15 * * * *" }
            : kind === "drawing_breach"
              ? {
                  venue: venue.trim().toLowerCase(),
                  symbol: symbol.trim().toUpperCase(),
                  interval: interval.trim() || "1h",
                  drawingId: drawingId.trim(),
                  comparator:
                    comparator === "pct_change_gte"
                      ? ("cross_above" as const)
                      : comparator,
                }
              : kind === "fasedscript"
                ? {
                    venue: venue.trim().toLowerCase(),
                    symbol: symbol.trim().toUpperCase(),
                    interval: interval.trim() || "1h",
                    scriptId: scriptId.trim() || "ema-rsi-trend",
                  }
                : {
                    venue: venue.trim().toLowerCase(),
                    symbol: symbol.trim().toUpperCase(),
                    interval: interval.trim() || "1h",
                    indicator: kind === "indicator" ? indicator : ("" as const),
                    comparator,
                    threshold: Number(threshold) || 0,
                  };

    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      await saveEventTrigger(core, {
        id,
        name: cleanName,
        kind,
        enabled: true,
        cooldownSeconds: cd,
        condition,
        action: {
          type: actionType,
          deskMode: actionType === "desk_cycle" ? deskMode : undefined,
          scriptId:
            actionType === "desk_cycle"
              ? scriptId.trim() || "ema-rsi-trend"
              : undefined,
          severity,
          sendTelegram,
          sendWebhook,
        },
      });
      resetForm();
      setModalOpen(false);
      setStatusMsg(t("Trigger saved"));
      await loadAll();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to save trigger"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleEvaluateAll() {
    if (busy) return;
    setBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const res = await evaluateAutomationNow(core);
      setStatusMsg(
        t("{evaluated} checked · {fired} fired", {
          evaluated: res.evaluated,
          fired: res.fired,
        }),
      );
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Evaluation failed"));
    } finally {
      setBusy(false);
    }
  }

  const stateBadge = automationStateLabel(state);
  const showTriggers = section === "triggers" || section === "all";
  const showAlerts = section === "alerts" || section === "all";

  return (
    <div
      className={`auto-panel ${section !== "all" ? "is-single" : ""}`}
      data-testid="event-triggers-panel"
    >
      <div className="auto-toolbar">
        <div className="auto-status-group">
          <span
            className={`f-pill ${
              state?.killSwitchActive
                ? "is-danger"
                : state?.paused
                  ? "is-warn"
                  : "is-ok"
            }`}
            data-testid="automation-state-badge"
          >
            <Shield size={12} aria-hidden="true" />
            {t(stateBadge)}
          </span>
          <span className="f-pill" data-testid="automation-unread-badge">
            <Bell size={12} aria-hidden="true" />
            {t("{count} unread", { count: unreadCount })}
          </span>
          {statusMsg && (
            <span className="f-pill" role="status">
              {statusMsg}
            </span>
          )}
        </div>

        <div className="auto-actions-group">
          {showTriggers && (
            <>
              {!state?.killSwitchActive && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={() =>
                    void runStateAction(state?.paused ? "resume" : "pause")
                  }
                >
                  {state?.paused ? (
                    <Play size={13} aria-hidden="true" />
                  ) : (
                    <Pause size={13} aria-hidden="true" />
                  )}
                  <span>{t(state?.paused ? "Resume" : "Pause")}</span>
                </button>
              )}
              <button
                type="button"
                className={`wt-btn-soft ${state?.killSwitchActive ? "" : "is-danger"}`}
                disabled={busy}
                onClick={() =>
                  void runStateAction(
                    state?.killSwitchActive ? "unkill" : "kill",
                  )
                }
              >
                <Shield size={13} aria-hidden="true" />
                <span>
                  {t(
                    state?.killSwitchActive
                      ? "Clear kill switch"
                      : "Kill switch",
                  )}
                </span>
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => void handleEvaluateAll()}
              >
                <Zap size={13} aria-hidden="true" />
                <span>{t("Evaluate now")}</span>
              </button>
              {!embedded && (
                <button
                  type="button"
                  className="wt-btn-rose-sm"
                  disabled={busy}
                  onClick={() => {
                    resetForm();
                    setModalOpen(true);
                  }}
                >
                  <Plus size={13} aria-hidden="true" />
                  <span>{t("New Trigger")}</span>
                </button>
              )}
            </>
          )}

          {showAlerts && (
            <>
              <button
                type="button"
                className={`tsk-chip ${unreadOnly ? "is-selected" : ""}`}
                aria-pressed={unreadOnly}
                onClick={() => setUnreadOnly((v) => !v)}
              >
                {t("Unread")}
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy || unreadCount === 0}
                onClick={() => {
                  setBusy(true);
                  void markNotificationsRead(core, { all: true })
                    .then(() => loadAll())
                    .finally(() => setBusy(false));
                }}
              >
                {t("Mark all read")}
              </button>
            </>
          )}

          {!embedded && (
            <>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Notification settings")}
                title={t("Notification settings")}
                onClick={() => openSettingsModal("notifications")}
              >
                <Settings size={14} aria-hidden="true" />
              </button>
              <button
                type="button"
                className="f-icon-btn"
                disabled={busy}
                aria-label={t("Refresh")}
                title={t("Refresh")}
                onClick={() => void loadAll()}
              >
                <RefreshCw size={14} aria-hidden="true" />
              </button>
            </>
          )}
        </div>
      </div>

      {error && (
        <div className="tsk-error" role="alert">
          {error}
        </div>
      )}

      <div className={section === "all" ? "auto-grid" : "auto-single"}>
        {showTriggers && (
          <section className="f-panel auto-card" aria-label={t("Triggers")}>
            <div className="auto-list" data-testid="triggers-list">
              {triggers.length === 0 ? (
                <div className="auto-empty">
                  <p>{t("No triggers configured")}</p>
                </div>
              ) : (
                triggers.map((tr) => (
                  <div
                    key={tr.id}
                    className="auto-item"
                    data-testid={`trigger-row-${tr.id}`}
                  >
                    <div className="auto-item-head">
                      <div className="auto-item-title-wrap">
                        <span
                          className={`tsk-dot ${tr.enabled ? "is-ok" : "is-warn"}`}
                          aria-hidden="true"
                        />
                        <span className="auto-item-title">{tr.name}</span>
                        <span className="f-pill">
                          {t(triggerKindLabel(tr.kind))}
                        </span>
                      </div>
                      <span className="f-pill f-mono">
                        {tr.fireCount}x · {tr.kind}
                      </span>
                    </div>
                    <div className="auto-item-meta">
                      {summarizeTriggerCondition(tr)}
                    </div>
                    <div className="auto-item-actions">
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => {
                          setBusy(true);
                          void saveEventTrigger(core, {
                            id: tr.id,
                            name: tr.name,
                            kind: tr.kind,
                            enabled: !tr.enabled,
                            cooldownSeconds: tr.cooldownSeconds,
                            condition: tr.condition,
                            action: tr.action,
                          })
                            .then(() => loadAll())
                            .finally(() => setBusy(false));
                        }}
                      >
                        {t(tr.enabled ? "Disable" : "Enable")}
                      </button>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => {
                          setBusy(true);
                          void testEventTrigger(core, tr.id, true)
                            .then((res) => {
                              setStatusMsg(res.summary);
                              return loadAll();
                            })
                            .catch((err) =>
                              setError(
                                err instanceof Error
                                  ? err.message
                                  : t("Test failed"),
                              ),
                            )
                            .finally(() => setBusy(false));
                        }}
                      >
                        {t("Test")}
                      </button>
                      <button
                        type="button"
                        className="f-icon-btn"
                        disabled={busy}
                        aria-label={`${t("Edit")}: ${tr.name}`}
                        title={t("Edit")}
                        onClick={() => openEditTrigger(tr)}
                      >
                        <Pencil size={13} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        className="f-icon-btn"
                        disabled={busy}
                        aria-label={`${t("Remove")}: ${tr.name}`}
                        title={t("Remove")}
                        onClick={() => {
                          setBusy(true);
                          void deleteEventTrigger(core, tr.id)
                            .then(() => loadAll())
                            .finally(() => setBusy(false));
                        }}
                      >
                        <Trash2 size={13} aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                ))
              )}
            </div>
          </section>
        )}

        {showAlerts && (
          <section className="f-panel auto-card" aria-label={t("Alerts inbox")}>
            <div className="auto-list" data-testid="notifications-list">
              {notifications.length === 0 ? (
                <div className="auto-empty">
                  <p>{t("No alerts")}</p>
                </div>
              ) : (
                notifications.map((ntf) => {
                  const sevTone =
                    ntf.severity === "critical"
                      ? "is-danger"
                      : ntf.severity === "warn"
                        ? "is-warn"
                        : "";
                  return (
                    <div
                      key={ntf.id}
                      className={`auto-item ${ntf.read ? "is-read" : ""}`}
                      data-testid={`notification-row-${ntf.id}`}
                    >
                      <div className="auto-item-head">
                        <div className="auto-item-title-wrap">
                          <span
                            className={`tsk-dot ${sevTone || "is-ok"}`}
                            aria-hidden="true"
                          />
                          <span className="auto-item-title">{ntf.title}</span>
                        </div>
                        <span className={`f-pill ${sevTone}`}>
                          {t(severityLabel(ntf.severity))}
                        </span>
                      </div>
                      <div className="auto-item-meta">{ntf.body}</div>
                      <div className="auto-item-actions">
                        {ntf.ticker && (
                          <button
                            type="button"
                            className="tsk-chip f-mono"
                            onClick={() => navigate("trade")}
                          >
                            {ntf.ticker}
                          </button>
                        )}
                        {ntf.deliveryStatus && (
                          <span className="f-pill">{ntf.deliveryStatus}</span>
                        )}
                        {!ntf.read && (
                          <button
                            type="button"
                            className="wt-btn-soft"
                            disabled={busy}
                            onClick={() => {
                              setBusy(true);
                              void markNotificationsRead(core, { id: ntf.id })
                                .then(() => loadAll())
                                .finally(() => setBusy(false));
                            }}
                          >
                            {t("Mark read")}
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          </section>
        )}
      </div>

      {modalOpen && (
        <TriggerEditorModal
          t={t}
          editingId={editingId}
          busy={busy}
          name={name}
          setName={setName}
          kind={kind}
          setKind={setKind}
          actionType={actionType}
          setActionType={setActionType}
          deskMode={deskMode}
          setDeskMode={setDeskMode}
          scriptId={scriptId}
          setScriptId={setScriptId}
          labScripts={labScripts}
          venue={venue}
          setVenue={setVenue}
          symbol={symbol}
          setSymbol={setSymbol}
          interval={interval}
          setInterval={setInterval}
          cooldown={cooldown}
          setCooldown={setCooldown}
          indicator={indicator}
          setIndicator={setIndicator}
          comparator={comparator}
          setComparator={setComparator}
          drawingId={drawingId}
          setDrawingId={setDrawingId}
          drawings={drawings}
          threshold={threshold}
          setThreshold={setThreshold}
          category={category}
          setCategory={setCategory}
          minPriorityPct={minPriorityPct}
          setMinPriorityPct={setMinPriorityPct}
          region={region}
          setRegion={setRegion}
          ticker={ticker}
          setTicker={setTicker}
          minSpreadPct={minSpreadPct}
          setMinSpreadPct={setMinSpreadPct}
          cronExpr={cronExpr}
          setCronExpr={setCronExpr}
          severity={severity}
          setSeverity={setSeverity}
          sendTelegram={sendTelegram}
          setSendTelegram={setSendTelegram}
          sendWebhook={sendWebhook}
          setSendWebhook={setSendWebhook}
          onClose={() => setModalOpen(false)}
          onSubmit={() => void handleSaveTrigger()}
        />
      )}
    </div>
  );
}
