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
import { Dialog } from "../shared";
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
  const unreadCountRef = useRef(unreadCount);
  unreadCountRef.current = unreadCount;

  const loadAll = useCallback(async () => {
    if (core.mode !== "ready") return;
    const needTriggers = section !== "alerts";
    const needAlerts = section !== "triggers";
    try {
      const [st, tr, ntfs, sc] = await Promise.all([
        getAutomationState(core),
        needTriggers ? listEventTriggers(core) : Promise.resolve(null),
        needAlerts
          ? listNotifications(core, { unreadOnly, limit: 50 })
          : Promise.resolve(null),
        needTriggers
          ? listLabScripts(core).catch(() => ({ scripts: [] }))
          : Promise.resolve(null),
      ]);
      const nextUnread = ntfs
        ? (ntfs.unreadCount ?? 0)
        : unreadCountRef.current;
      setState(st);
      if (tr) setTriggers(tr.triggers ?? []);
      if (ntfs) {
        setNotifications(ntfs.notifications ?? []);
        setUnreadCount(nextUnread);
      }
      if (sc) setLabScripts(sc.scripts ?? []);
      onStateChangeRef.current?.(st, ntfs ? nextUnread : undefined);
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
        <Dialog
          title={editingId ? t("Edit Trigger") : t("New Trigger")}
          onClose={() => setModalOpen(false)}
          wide
          className="tsk-modal"
        >
          <form
            className="auto-form"
            onSubmit={(e) => {
              e.preventDefault();
              void handleSaveTrigger();
            }}
          >
            <div className="auto-form-row">
              <div className="auto-field auto-span-2">
                <label htmlFor="auto-trig-name">{t("Trigger name")}</label>
                <input
                  id="auto-trig-name"
                  type="text"
                  aria-label={t("Trigger name")}
                  placeholder={t("Energy Shock Monitor")}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  required
                />
              </div>
            </div>

            <div className="auto-form-row">
              <div className="auto-field">
                <label htmlFor="auto-trig-kind">{t("Trigger kind")}</label>
                <select
                  id="auto-trig-kind"
                  aria-label={t("Trigger kind")}
                  value={kind}
                  onChange={(e) => {
                    const nextKind = e.target.value as TriggerKind;
                    setKind(nextKind);
                    if (
                      nextKind === "drawing_breach" &&
                      comparator === "pct_change_gte"
                    ) {
                      setComparator("cross_above");
                    }
                  }}
                >
                  <option value="news">{t("News")}</option>
                  <option value="price">{t("Price")}</option>
                  <option value="indicator">{t("Indicator")}</option>
                  <option value="drawing_breach">{t("Chart level")}</option>
                  <option value="fasedscript">{t("FasedScript")}</option>
                  <option value="prediction">{t("Prediction spread")}</option>
                  <option value="cron">{t("Scheduled")}</option>
                </select>
              </div>
              <div className="auto-field">
                <label htmlFor="auto-trig-action">{t("Action")}</label>
                <select
                  id="auto-trig-action"
                  aria-label={t("Action")}
                  value={actionType}
                  onChange={(e) =>
                    setActionType(e.target.value as TriggerActionType)
                  }
                >
                  <option value="notify">{t("Notify")}</option>
                  <option value="jev_triage">{t("AI Triage")}</option>
                  <option value="agent_prompt">{t("Agent prompt")}</option>
                  <option value="paper_alert">{t("Paper alert")}</option>
                  <option value="desk_cycle">{t("Desk cycle")}</option>
                </select>
              </div>
            </div>

            {actionType === "desk_cycle" && (
              <div className="auto-form-row">
                <div className="auto-field">
                  <label htmlFor="auto-trig-desk-mode">{t("Desk mode")}</label>
                  <select
                    id="auto-trig-desk-mode"
                    aria-label={t("Desk mode")}
                    value={deskMode}
                    onChange={(e) =>
                      setDeskMode(e.target.value as "shadow" | "paper")
                    }
                  >
                    <option value="paper">{t("Paper")}</option>
                    <option value="shadow">{t("Dry run")}</option>
                  </select>
                </div>
                {kind !== "fasedscript" && (
                  <div className="auto-field">
                    <label htmlFor="auto-trig-action-script">
                      {t("FasedScript")}
                    </label>
                    <select
                      id="auto-trig-action-script"
                      aria-label={t("FasedScript")}
                      value={scriptId}
                      onChange={(e) => setScriptId(e.target.value)}
                    >
                      {labScripts.length > 0 ? (
                        labScripts.map((sc) => (
                          <option key={sc.id} value={sc.id}>
                            {sc.name}
                          </option>
                        ))
                      ) : (
                        <option value="ema-rsi-trend">ema-rsi-trend</option>
                      )}
                    </select>
                  </div>
                )}
              </div>
            )}

            {(kind === "price" ||
              kind === "indicator" ||
              kind === "drawing_breach" ||
              kind === "fasedscript") && (
              <>
                <div className="auto-form-row auto-cols-3">
                  <div className="auto-field">
                    <label htmlFor="auto-trig-venue">{t("Venue")}</label>
                    <select
                      id="auto-trig-venue"
                      aria-label={t("Venue")}
                      value={venue}
                      onChange={(e) => setVenue(e.target.value)}
                    >
                      <option value="hyperliquid">Hyperliquid</option>
                      <option value="binance">Binance</option>
                      <option value="bybit">Bybit</option>
                      <option value="kraken">Kraken</option>
                      <option value="solana">Solana</option>
                    </select>
                  </div>
                  <div className="auto-field">
                    <label htmlFor="auto-trig-symbol">{t("Symbol")}</label>
                    <input
                      id="auto-trig-symbol"
                      type="text"
                      aria-label={t("Symbol")}
                      value={symbol}
                      onChange={(e) => setSymbol(e.target.value)}
                    />
                  </div>
                  <div className="auto-field">
                    <label htmlFor="auto-trig-iv">{t("Interval")}</label>
                    <select
                      id="auto-trig-iv"
                      aria-label={t("Interval")}
                      value={interval}
                      onChange={(e) => setInterval(e.target.value)}
                    >
                      <option value="1m">1m</option>
                      <option value="5m">5m</option>
                      <option value="15m">15m</option>
                      <option value="1h">1h</option>
                      <option value="4h">4h</option>
                    </select>
                  </div>
                </div>
                {kind === "fasedscript" ? (
                  <div className="auto-form-row">
                    <div className="auto-field">
                      <label htmlFor="auto-trig-script">
                        {t("FasedScript")}
                      </label>
                      <select
                        id="auto-trig-script"
                        aria-label={t("FasedScript")}
                        value={scriptId}
                        onChange={(e) => setScriptId(e.target.value)}
                      >
                        {labScripts.length > 0 ? (
                          labScripts.map((sc) => (
                            <option key={sc.id} value={sc.id}>
                              {sc.name}
                            </option>
                          ))
                        ) : (
                          <option value="ema-rsi-trend">ema-rsi-trend</option>
                        )}
                      </select>
                    </div>
                    <div className="auto-field">
                      <label htmlFor="auto-trig-cd-script">
                        {t("Cooldown (s)")}
                      </label>
                      <input
                        id="auto-trig-cd-script"
                        type="number"
                        min="10"
                        max="86400"
                        aria-label={t("Cooldown (s)")}
                        value={cooldown}
                        onChange={(e) => setCooldown(e.target.value)}
                      />
                    </div>
                  </div>
                ) : (
                  <>
                    <div className="auto-form-row">
                      {kind === "indicator" && (
                        <div className="auto-field">
                          <label htmlFor="auto-trig-ind">
                            {t("Indicator")}
                          </label>
                          <select
                            id="auto-trig-ind"
                            aria-label={t("Indicator")}
                            value={indicator}
                            onChange={(e) =>
                              setIndicator(e.target.value as TriggerIndicator)
                            }
                          >
                            <option value="rsi_14">RSI(14)</option>
                            <option value="ema_cross">EMA 9/21</option>
                            <option value="vwap_cross">VWAP Cross</option>
                            <option value="volume_spike">Volume Spike</option>
                            <option value="cvd_delta">CVD Delta</option>
                          </select>
                        </div>
                      )}
                      <div className="auto-field">
                        <label htmlFor="auto-trig-comp">
                          {t("Comparator")}
                        </label>
                        <select
                          id="auto-trig-comp"
                          aria-label={t("Comparator")}
                          value={comparator}
                          onChange={(e) =>
                            setComparator(e.target.value as TriggerComparator)
                          }
                        >
                          <option value="above">{t("Above")}</option>
                          <option value="below">{t("Below")}</option>
                          <option value="cross_above">
                            {t("Cross above")}
                          </option>
                          <option value="cross_below">
                            {t("Cross below")}
                          </option>
                          {kind !== "drawing_breach" && (
                            <option value="pct_change_gte">
                              {t("% change")}
                            </option>
                          )}
                        </select>
                      </div>
                    </div>
                    <div className="auto-form-row">
                      {kind === "drawing_breach" ? (
                        <div className="auto-field">
                          <label htmlFor="auto-trig-drawing">
                            {t("Chart level")}
                          </label>
                          <input
                            id="auto-trig-drawing"
                            type="text"
                            list="auto-trig-drawings-list"
                            aria-label={t("Chart level")}
                            placeholder={t("Select chart drawing")}
                            value={drawingId}
                            onChange={(e) => setDrawingId(e.target.value)}
                          />
                          <datalist id="auto-trig-drawings-list">
                            {drawings.map((d) => (
                              <option key={d.id} value={d.id}>
                                {d.label
                                  ? `${d.label} (${d.kind})`
                                  : `${d.kind} @ ${d.p1.price}`}
                              </option>
                            ))}
                          </datalist>
                        </div>
                      ) : (
                        <div className="auto-field">
                          <label htmlFor="auto-trig-thresh">
                            {t("Threshold")}
                          </label>
                          <input
                            id="auto-trig-thresh"
                            type="number"
                            step="any"
                            aria-label={t("Threshold")}
                            value={threshold}
                            onChange={(e) => setThreshold(e.target.value)}
                          />
                        </div>
                      )}
                      <div className="auto-field">
                        <label htmlFor="auto-trig-cd">
                          {t("Cooldown (s)")}
                        </label>
                        <input
                          id="auto-trig-cd"
                          type="number"
                          min="10"
                          max="86400"
                          aria-label={t("Cooldown (s)")}
                          value={cooldown}
                          onChange={(e) => setCooldown(e.target.value)}
                        />
                      </div>
                    </div>
                  </>
                )}
              </>
            )}

            {kind === "news" && (
              <div className="auto-form-row">
                <div className="auto-field">
                  <label htmlFor="auto-trig-cat">{t("Category")}</label>
                  <select
                    id="auto-trig-cat"
                    aria-label={t("Category")}
                    value={category}
                    onChange={(e) => setCategory(e.target.value)}
                  >
                    <option value="">{t("All")}</option>
                    <option value="macro">{t("Macro")}</option>
                    <option value="crypto">{t("Crypto")}</option>
                    <option value="policy">{t("Policy")}</option>
                    <option value="geopolitics">{t("Geopolitics")}</option>
                    <option value="energy">{t("Energy")}</option>
                    <option value="conflict">{t("Conflict")}</option>
                    <option value="seismic">{t("Seismic")}</option>
                  </select>
                </div>
                <div className="auto-field">
                  <label htmlFor="auto-trig-urg">{t("Min priority (%)")}</label>
                  <input
                    id="auto-trig-urg"
                    type="number"
                    step="5"
                    min="0"
                    max="100"
                    aria-label={t("Min priority (%)")}
                    value={minPriorityPct}
                    onChange={(e) => setMinPriorityPct(e.target.value)}
                  />
                </div>
                <div className="auto-field">
                  <label htmlFor="auto-trig-reg">{t("Region")}</label>
                  <input
                    id="auto-trig-reg"
                    type="text"
                    aria-label={t("Region")}
                    placeholder={t("All regions")}
                    value={region}
                    onChange={(e) => setRegion(e.target.value)}
                  />
                </div>
                <div className="auto-field">
                  <label htmlFor="auto-trig-ticker">{t("Ticker")}</label>
                  <input
                    id="auto-trig-ticker"
                    type="text"
                    aria-label={t("Ticker")}
                    placeholder="BTC"
                    value={ticker}
                    onChange={(e) => setTicker(e.target.value)}
                  />
                </div>
              </div>
            )}

            {kind === "prediction" && (
              <div className="auto-form-row">
                <div className="auto-field">
                  <label htmlFor="auto-trig-spread">{t("Min spread %")}</label>
                  <input
                    id="auto-trig-spread"
                    type="number"
                    step="0.5"
                    min="0"
                    max="100"
                    aria-label={t("Min spread %")}
                    value={minSpreadPct}
                    onChange={(e) => setMinSpreadPct(e.target.value)}
                  />
                </div>
                <div className="auto-field">
                  <label htmlFor="auto-trig-cd-pred">{t("Cooldown (s)")}</label>
                  <input
                    id="auto-trig-cd-pred"
                    type="number"
                    min="10"
                    max="86400"
                    value={cooldown}
                    onChange={(e) => setCooldown(e.target.value)}
                  />
                </div>
              </div>
            )}

            {kind === "cron" && (
              <div className="auto-form-row">
                <div className="auto-field">
                  <label htmlFor="auto-trig-cron">{t("Cron schedule")}</label>
                  <input
                    id="auto-trig-cron"
                    type="text"
                    aria-label={t("Cron schedule")}
                    value={cronExpr}
                    onChange={(e) => setCronExpr(e.target.value)}
                  />
                </div>
                <div className="auto-field">
                  <label htmlFor="auto-trig-cd-cron">{t("Cooldown (s)")}</label>
                  <input
                    id="auto-trig-cd-cron"
                    type="number"
                    min="10"
                    max="86400"
                    value={cooldown}
                    onChange={(e) => setCooldown(e.target.value)}
                  />
                </div>
              </div>
            )}

            <div className="auto-form-row">
              <div className="auto-field">
                <label htmlFor="auto-trig-sev">{t("Severity")}</label>
                <select
                  id="auto-trig-sev"
                  aria-label={t("Severity")}
                  value={severity}
                  onChange={(e) =>
                    setSeverity(e.target.value as NotificationSeverity)
                  }
                >
                  <option value="info">{t("Info")}</option>
                  <option value="warn">{t("Warning")}</option>
                  <option value="critical">{t("Critical")}</option>
                </select>
              </div>
              <div className="auto-checks">
                <label className="auto-checkbox">
                  <input
                    type="checkbox"
                    checked={sendTelegram}
                    onChange={(e) => setSendTelegram(e.target.checked)}
                  />
                  {t("Telegram")}
                </label>
                <label className="auto-checkbox">
                  <input
                    type="checkbox"
                    checked={sendWebhook}
                    onChange={(e) => setSendWebhook(e.target.checked)}
                  />
                  {t("Webhook")}
                </label>
              </div>
            </div>

            <div className="tsk-modal-foot">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setModalOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={busy || !name.trim()}
              >
                {t("Save trigger")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </div>
  );
}
