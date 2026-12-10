import { useCallback, useEffect, useMemo, useState } from "react";
import {
  deleteEventTrigger,
  listEventTriggers,
  saveEventTrigger,
  testEventTrigger,
  type EventTrigger,
  type TriggerComparator,
} from "../automation";
import {
  deleteDrawing,
  formatMarketPrice,
  saveDrawing,
  venueDisplayName,
} from "../market-data";
import {
  ArrowUpRight,
  Bell,
  Check,
  Pause,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Trash2,
  X,
} from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";

type AlertFilter = "all" | "armed" | "fired" | "paused";

const PRICE_ALERT_VENUES = [
  { id: "hyperliquid", label: "Hyperliquid" },
  { id: "solana", label: "Solana" },
  { id: "binance", label: "Binance" },
  { id: "coinbase", label: "Coinbase" },
] as const;

function comparatorShort(comp?: string): string {
  switch (comp) {
    case "cross_above":
      return "Cross ↑";
    case "cross_below":
      return "Cross ↓";
    case "above":
      return ">";
    case "below":
      return "<";
    default:
      return comp || "Cross ↑";
  }
}

export function PriceAlertsManager() {
  const { t } = useUI();
  const { core, navigate, streamClient } = useWorkspace();

  const [alerts, setAlerts] = useState<EventTrigger[]>([]);
  const [filter, setFilter] = useState<AlertFilter>("all");
  const [loading, setLoading] = useState(false);
  const [busyId, setBusyId] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  // Quick-add state
  const [venue, setVenue] = useState("hyperliquid");
  const [symbol, setSymbol] = useState("BTC");
  const [comparator, setComparator] =
    useState<TriggerComparator>("cross_above");
  const [thresholdInput, setThresholdInput] = useState("");
  const [oneShot, setOneShot] = useState(false);

  // Inline threshold edit state
  const [editingId, setEditingId] = useState("");
  const [editThreshold, setEditThreshold] = useState("");
  const [editComparator, setEditComparator] =
    useState<TriggerComparator>("cross_above");

  const loadAlerts = useCallback(async () => {
    if (core.mode !== "ready") return;
    setLoading(true);
    setError("");
    try {
      const res = await listEventTriggers(core);
      const priceList = (res.triggers ?? []).filter(
        (tr) => tr.kind === "price" || tr.kind === "drawing_breach",
      );
      setAlerts(priceList);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Load failed"));
    } finally {
      setLoading(false);
    }
  }, [core, t]);

  useEffect(() => {
    void loadAlerts();
  }, [loadAlerts]);

  useEffect(() => {
    if (core.mode !== "ready" || !streamClient) return;
    return streamClient.subscribe("automation", (msg) => {
      const payload = msg.payload as { type?: string } | undefined;
      if (
        payload?.type === "trigger_updated" ||
        payload?.type === "trigger_deleted" ||
        payload?.type === "trigger_fired"
      ) {
        void loadAlerts();
      }
    });
  }, [core.mode, streamClient, loadAlerts]);

  const counts = useMemo(() => {
    let armed = 0;
    let fired = 0;
    let paused = 0;
    for (const a of alerts) {
      if (a.enabled) armed++;
      else paused++;
      if ((a.fireCount ?? 0) > 0 || (a.lastFiredAt ?? 0) > 0) fired++;
    }
    return { all: alerts.length, armed, fired, paused };
  }, [alerts]);

  const visibleAlerts = useMemo(() => {
    return alerts.filter((a) => {
      if (filter === "armed") return a.enabled;
      if (filter === "paused") return !a.enabled;
      if (filter === "fired") {
        return (a.fireCount ?? 0) > 0 || (a.lastFiredAt ?? 0) > 0;
      }
      return true;
    });
  }, [alerts, filter]);

  async function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    const rawSym = symbol.trim();
    const sym =
      venue.trim().toLowerCase() === "solana"
        ? rawSym
        : rawSym.includes(":")
          ? (() => {
              const [dex, coin] = rawSym.split(":", 2);
              return `${dex.toLowerCase()}:${(coin || "").toUpperCase()}`;
            })()
          : rawSym.toUpperCase();
    const px = Number(thresholdInput);
    if (core.mode !== "ready" || !sym || !Number.isFinite(px) || px <= 0) {
      return;
    }
    setBusyId("__add__");
    setError("");
    setNotice("");
    try {
      const drawId = `draw-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
      const trigId = `alert-${drawId}`.slice(0, 64);
      await saveEventTrigger(core, {
        id: trigId,
        name: `${sym} @ ${formatMarketPrice(px)}`.slice(0, 64),
        kind: "price",
        enabled: true,
        oneShot,
        cooldownSeconds: 60,
        condition: {
          venue,
          symbol: sym,
          interval: "1m",
          drawingId: drawId,
          comparator,
          threshold: px,
        },
        action: {
          type: "notify",
          sendTelegram: true,
          severity: "warn",
        },
      });
      await saveDrawing(core, {
        id: drawId,
        venue,
        symbol: sym,
        interval: "1m",
        kind: "alert_line",
        p1: { time: Math.floor(Date.now() / 1000), price: px },
        label: `ALERT ${formatMarketPrice(px)}`,
      }).catch(() => {});
      setThresholdInput("");
      setNotice(`${sym} @ ${formatMarketPrice(px)}`);
      await loadAlerts();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleToggleEnabled(tr: EventTrigger) {
    if (core.mode !== "ready") return;
    setBusyId(tr.id);
    setError("");
    try {
      await saveEventTrigger(core, {
        id: tr.id,
        name: tr.name,
        kind: tr.kind,
        enabled: !tr.enabled,
        oneShot: tr.oneShot,
        cooldownSeconds: tr.cooldownSeconds,
        condition: tr.condition,
        action: tr.action,
      });
      await loadAlerts();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleSaveEdit(tr: EventTrigger) {
    const px = Number(editThreshold);
    if (core.mode !== "ready" || !Number.isFinite(px) || px <= 0) return;
    setBusyId(tr.id);
    setError("");
    try {
      const sym = tr.condition.symbol || "BTC";
      await saveEventTrigger(core, {
        id: tr.id,
        name: `${sym} @ ${formatMarketPrice(px)}`.slice(0, 64),
        kind: tr.kind,
        enabled: true,
        oneShot: tr.oneShot,
        cooldownSeconds: tr.cooldownSeconds,
        condition: {
          ...tr.condition,
          comparator: editComparator,
          threshold: px,
        },
        action: tr.action,
      });
      const drawId =
        tr.condition.drawingId ||
        (tr.id.startsWith("alert-") ? tr.id.slice(6) : "");
      if (drawId && tr.condition.venue && tr.condition.symbol) {
        await saveDrawing(core, {
          id: drawId,
          venue: tr.condition.venue,
          symbol: tr.condition.symbol,
          interval: tr.condition.interval || "1m",
          kind: "alert_line",
          p1: { time: Math.floor(Date.now() / 1000), price: px },
          label: `ALERT ${formatMarketPrice(px)}`,
        }).catch(() => {});
      }
      setEditingId("");
      await loadAlerts();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleTest(tr: EventTrigger) {
    if (core.mode !== "ready") return;
    setBusyId(tr.id);
    setError("");
    setNotice("");
    try {
      const res = await testEventTrigger(core, tr.id, true);
      setNotice(
        res.summary ||
          `${tr.name}: ${res.matched ? "Matched" : "Not met"}${
            typeof res.metricValue === "number" && res.metricValue > 0
              ? ` (${formatMarketPrice(res.metricValue)})`
              : ""
          }`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Load failed"));
    } finally {
      setBusyId("");
    }
  }

  async function handleDelete(tr: EventTrigger) {
    if (core.mode !== "ready") return;
    setBusyId(tr.id);
    setError("");
    try {
      await deleteEventTrigger(core, tr.id);
      const drawId =
        tr.condition.drawingId ||
        (tr.id.startsWith("alert-") ? tr.id.slice(6) : "");
      if (drawId) {
        await deleteDrawing(core, drawId).catch(() => {});
      }
      await loadAlerts();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Action failed"));
    } finally {
      setBusyId("");
    }
  }

  function handleJumpToChart(tr: EventTrigger) {
    const v = tr.condition.venue || "hyperliquid";
    const s = tr.condition.symbol || "BTC";
    const iv = tr.condition.interval || "1h";
    try {
      sessionStorage.setItem(
        "fased.trade.focus.v1",
        JSON.stringify({ venue: v, symbol: s, interval: iv }),
      );
    } catch {
      // ignore storage errors
    }
    navigate("trade");
  }

  return (
    <div
      className="settings-modal-card ntf-alerts-card"
      data-testid="notifications-price-alerts-card"
    >
      <div className="ntf-alerts-head">
        <div className="ntf-alerts-title">
          <Bell size={14} aria-hidden="true" />
          <h3>{t("Price Alerts")}</h3>
          <span className="ntf-alerts-count f-mono">{counts.armed}</span>
        </div>
        <div className="ntf-alerts-filters" role="tablist">
          {(
            [
              ["all", `All (${counts.all})`],
              ["armed", `Armed (${counts.armed})`],
              ["fired", `Fired (${counts.fired})`],
              ["paused", `Paused (${counts.paused})`],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={filter === id}
              className={`ntf-filter-pill${filter === id ? " is-active" : ""}`}
              onClick={() => setFilter(id)}
            >
              {label}
            </button>
          ))}
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh")}
            disabled={loading}
            onClick={() => void loadAlerts()}
          >
            <RefreshCw size={13} aria-hidden="true" />
          </button>
        </div>
      </div>

      <form
        className="ntf-alerts-add-form"
        onSubmit={(e) => void handleAdd(e)}
        data-testid="notifications-price-alert-form"
      >
        <select
          aria-label="Venue"
          value={venue}
          onChange={(e) => setVenue(e.target.value)}
        >
          {PRICE_ALERT_VENUES.map((v) => (
            <option key={v.id} value={v.id}>
              {v.label}
            </option>
          ))}
        </select>
        <input
          type="text"
          aria-label="Symbol"
          placeholder="BTC"
          value={symbol}
          onChange={(e) => setSymbol(e.target.value)}
          className="f-mono ntf-alerts-sym-input"
        />
        <select
          aria-label={t("Alert condition")}
          value={comparator}
          onChange={(e) => setComparator(e.target.value as TriggerComparator)}
        >
          <option value="cross_above">{t("Cross Above")}</option>
          <option value="cross_below">{t("Cross Below")}</option>
          <option value="above">Above</option>
          <option value="below">Below</option>
        </select>
        <input
          type="number"
          step="any"
          min="0"
          aria-label={t("Target price")}
          placeholder={t("Target price")}
          value={thresholdInput}
          onChange={(e) => setThresholdInput(e.target.value)}
          className="f-mono ntf-alerts-px-input"
        />
        <label className="ntf-alerts-oneshot">
          <input
            type="checkbox"
            checked={oneShot}
            onChange={(e) => setOneShot(e.target.checked)}
          />
          <span>One-shot</span>
        </label>
        <button
          type="submit"
          className="primary ntf-alerts-add-btn"
          data-testid="notifications-price-alert-add-btn"
          disabled={busyId === "__add__" || !thresholdInput.trim()}
        >
          <Plus size={13} aria-hidden="true" />
          <span>{t("Add")}</span>
        </button>
      </form>

      {error && (
        <p className="wt-neg ntf-alerts-feedback" role="alert">
          {error}
        </p>
      )}
      {notice && !error && (
        <p className="ntf-alerts-feedback f-mono" role="status">
          {notice}
        </p>
      )}

      {visibleAlerts.length === 0 ? (
        <p className="subtle ntf-alerts-empty">{t("No active alerts")}</p>
      ) : (
        <div className="wt-hairline-table ntf-alerts-list">
          {visibleAlerts.map((tr) => {
            const isEditing = editingId === tr.id;
            const busy = busyId === tr.id;
            const sym = tr.condition.symbol || tr.name;
            const px = tr.condition.threshold ?? 0;
            return (
              <div
                key={tr.id}
                className="wt-hairline-row ntf-alerts-row"
                data-testid={`notifications-price-alert-row-${tr.id}`}
              >
                <div className="ntf-alerts-row-main">
                  <button
                    type="button"
                    className="ntf-alerts-sym-btn f-mono"
                    onClick={() => handleJumpToChart(tr)}
                    title={t("Open chart")}
                  >
                    <strong>{sym}</strong>
                    <span className="subtle">
                      {venueDisplayName(tr.condition.venue || "hyperliquid")}
                    </span>
                    <ArrowUpRight size={11} aria-hidden="true" />
                  </button>

                  {isEditing ? (
                    <span className="ntf-alerts-edit-inline">
                      <select
                        aria-label={t("Alert condition")}
                        value={editComparator}
                        onChange={(e) =>
                          setEditComparator(e.target.value as TriggerComparator)
                        }
                      >
                        <option value="cross_above">{t("Cross Above")}</option>
                        <option value="cross_below">{t("Cross Below")}</option>
                        <option value="above">Above</option>
                        <option value="below">Below</option>
                      </select>
                      <input
                        type="number"
                        step="any"
                        min="0"
                        value={editThreshold}
                        onChange={(e) => setEditThreshold(e.target.value)}
                        className="f-mono"
                      />
                      <button
                        type="button"
                        className="icon-button"
                        aria-label={t("Save")}
                        disabled={busy}
                        onClick={() => void handleSaveEdit(tr)}
                      >
                        <Check size={12} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        className="icon-button"
                        aria-label={t("Cancel")}
                        onClick={() => setEditingId("")}
                      >
                        <X size={12} aria-hidden="true" />
                      </button>
                    </span>
                  ) : (
                    <span className="ntf-alerts-cond f-mono">
                      <span>{comparatorShort(tr.condition.comparator)}</span>
                      <strong>
                        {px > 0
                          ? formatMarketPrice(px)
                          : tr.condition.drawingId}
                      </strong>
                    </span>
                  )}

                  <span className="ntf-alerts-badges">
                    <span
                      className={`ntf-alert-chip ${tr.enabled ? "is-armed" : "is-paused"}`}
                    >
                      {tr.enabled ? "Armed" : "Paused"}
                    </span>
                    {tr.oneShot && <span className="ntf-alert-chip">1×</span>}
                    {tr.fireCount > 0 && (
                      <span className="ntf-alert-chip f-mono">
                        Fired {tr.fireCount}×
                      </span>
                    )}
                  </span>
                </div>

                <div className="ntf-alerts-row-actions">
                  {tr.kind === "price" && !isEditing && (
                    <button
                      type="button"
                      className="icon-button"
                      aria-label="Edit"
                      disabled={busy}
                      onClick={() => {
                        setEditingId(tr.id);
                        setEditThreshold(String(px || ""));
                        setEditComparator(
                          (tr.condition.comparator as TriggerComparator) ||
                            "cross_above",
                        );
                      }}
                    >
                      <Pencil size={12} aria-hidden="true" />
                    </button>
                  )}
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={tr.enabled ? "Pause" : "Resume"}
                    disabled={busy}
                    onClick={() => void handleToggleEnabled(tr)}
                  >
                    {tr.enabled ? (
                      <Pause size={12} aria-hidden="true" />
                    ) : (
                      <Play size={12} aria-hidden="true" />
                    )}
                  </button>
                  <button
                    type="button"
                    className="secondary ntf-alerts-test-btn"
                    disabled={busy}
                    onClick={() => void handleTest(tr)}
                  >
                    Test
                  </button>
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={t("Delete alert")}
                    disabled={busy}
                    onClick={() => void handleDelete(tr)}
                  >
                    <Trash2 size={12} aria-hidden="true" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
