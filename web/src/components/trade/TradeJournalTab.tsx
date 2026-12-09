import { useCallback, useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  CandlestickChart,
  Check,
  Download,
  Pencil,
  Plus,
  RefreshCw,
  Tag,
  Trash2,
  TrendingUp,
  Upload,
  X,
} from "../../icons";
import {
  annotateDeskJournal,
  deleteDeskLesson,
  importDeskJournalCSV,
  listDeskJournal,
  listDeskLessons,
  syncDeskJournal,
  saveDeskLesson,
  type JournalEntry,
  type LessonRecord,
} from "../../quantlab-desk";
import { Dialog } from "../shared";
import {
  buildEquityDrawdownSvg,
  computeTradeJournalAnalytics,
  downloadJournalCsvTemplate,
  normalizeJournalEntryOutcome,
  type JournalAttributionDimension,
} from "./trade-journal-analytics";

function fmtUsdSigned(value: number): string {
  const abs = Math.abs(value);
  const formatted = abs >= 1000 ? abs.toFixed(0) : abs.toFixed(2);
  if (value > 0.0001) return `+$${formatted}`;
  if (value < -0.0001) return `-$${formatted}`;
  return "$0.00";
}

function fmtUsdAbs(value: number): string {
  const abs = Math.abs(value);
  return `$${abs >= 1000 ? abs.toFixed(0) : abs.toFixed(2)}`;
}

function fmtCompactCellUsd(value: number): string {
  const abs = Math.abs(value);
  const num =
    abs >= 1000
      ? `${(abs / 1000).toFixed(1)}k`
      : abs >= 100
        ? abs.toFixed(0)
        : abs.toFixed(1);
  if (value > 0.0001) return `+$${num}`;
  if (value < -0.0001) return `-$${num}`;
  return "$0";
}

export function TradeJournalTab({
  defaultSymbol = "BTC",
  onReplayOnChart,
}: {
  defaultSymbol?: string;
  onReplayOnChart?: (venue: string, symbol: string) => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [entries, setEntries] = useState<JournalEntry[]>([]);
  const [lessons, setLessons] = useState<LessonRecord[]>([]);
  const [symbolFilter, setSymbolFilter] = useState("");
  const [outcomeFilter, setOutcomeFilter] = useState("ALL");
  const [sourceFilter, setSourceFilter] = useState("ALL");
  const [tagFilter, setTagFilter] = useState("");
  const [attrDim, setAttrDim] = useState<JournalAttributionDimension>("setup");
  const [selectedDay, setSelectedDay] = useState<string>("");

  const [newCategory, setNewCategory] = useState("risk");
  const [newSymbol, setNewSymbol] = useState(defaultSymbol);
  const [newRule, setNewRule] = useState("");

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editSetupTag, setEditSetupTag] = useState("");
  const [editTags, setEditTags] = useState("");
  const [editNotes, setEditNotes] = useState("");

  const [importOpen, setImportOpen] = useState(false);
  const [csvText, setCsvText] = useState("");
  const [importVenue, setImportVenue] = useState("hyperliquid");
  const [importSetupTag, setImportSetupTag] = useState("");
  const [importTags, setImportTags] = useState("");

  const [busy, setBusy] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const refresh = useCallback(async () => {
    if (core.mode !== "ready") return;
    setError("");
    try {
      const [jRes, lRes] = await Promise.all([
        listDeskJournal(core, {
          symbol: symbolFilter.trim() || undefined,
          outcome: outcomeFilter === "ALL" ? undefined : outcomeFilter,
          source: sourceFilter === "ALL" ? undefined : sourceFilter,
          tag: tagFilter.trim() || undefined,
          limit: 250,
        }),
        listDeskLessons(core, 100),
      ]);
      setEntries(jRes.journal ?? []);
      setLessons(lRes.lessons ?? []);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [core, outcomeFilter, sourceFilter, symbolFilter, tagFilter]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const analytics = useMemo(
    () => computeTradeJournalAnalytics(entries),
    [entries],
  );
  const equitySvg = useMemo(
    () => buildEquityDrawdownSvg(analytics.equityCurve, 560, 176),
    [analytics.equityCurve],
  );

  const visibleEntries = useMemo(() => {
    if (!selectedDay) return entries;
    return entries.filter((entry) => {
      const ts = entry.createdAt || entry.updatedAt || 0;
      if (!ts) return false;
      return new Date(ts).toISOString().slice(0, 10) === selectedDay;
    });
  }, [entries, selectedDay]);

  const attrRows = useMemo(() => {
    switch (attrDim) {
      case "tag":
        return analytics.byTag;
      case "symbol":
        return analytics.bySymbol;
      case "source":
        return analytics.bySource;
      default:
        return analytics.bySetup;
    }
  }, [analytics, attrDim]);

  async function handleSyncFills() {
    if (core.mode !== "ready" || syncing) return;
    setSyncing(true);
    setError("");
    setNotice("");
    try {
      const res = await syncDeskJournal(core);
      setNotice(
        `${t("Synced fills")}: ${res.synced} ${t("new")} · ${res.total} ${t("total")}`,
      );
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSyncing(false);
    }
  }

  async function handleImportCSV(e: React.FormEvent) {
    e.preventDefault();
    if (!csvText.trim() || busy) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await importDeskJournalCSV(core, {
        csv: csvText,
        venue: importVenue,
        setupTag: importSetupTag.trim() || undefined,
        tags: importTags
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
      });
      setNotice(
        `${t("Imported trades")}: ${res.imported} · ${t("Skipped")}: ${res.skipped}`,
      );
      setCsvText("");
      setImportOpen(false);
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleCsvFileSelected(file: File | undefined) {
    if (!file) return;
    try {
      const text = await file.text();
      setCsvText(text);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  function startEditEntry(entry: JournalEntry) {
    setEditingId(entry.id);
    setEditSetupTag(entry.setupTag || "");
    setEditTags((entry.tags ?? []).join(", "));
    setEditNotes(entry.notes || "");
  }

  async function handleSaveAnnotation(id: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const updated = await annotateDeskJournal(core, id, {
        setupTag: editSetupTag.trim(),
        tags: editTags
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
        notes: editNotes.trim(),
      });
      setEntries((prev) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      setEditingId(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleAddLesson(e: React.FormEvent) {
    e.preventDefault();
    if (!newRule.trim()) return;
    setBusy(true);
    setError("");
    try {
      await saveDeskLesson(core, {
        category: newCategory,
        symbol: newSymbol.trim().toUpperCase(),
        rule: newRule.trim(),
      });
      setNewRule("");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleLesson(lesson: LessonRecord) {
    setBusy(true);
    setError("");
    try {
      await saveDeskLesson(core, {
        id: lesson.id,
        category: lesson.category,
        symbol: lesson.symbol,
        rule: lesson.rule,
        sourceTradeId: lesson.sourceTradeId,
        active: !lesson.active,
      });
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteLesson(id: string) {
    setBusy(true);
    setError("");
    try {
      await deleteDeskLesson(core, id);
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  function handleSelectAttributionRow(key: string) {
    if (key === "untagged" || key === "UNKNOWN") return;
    if (attrDim === "source") {
      setSourceFilter((prev) => (prev === key ? "ALL" : key));
    } else if (attrDim === "symbol") {
      setSymbolFilter((prev) => (prev === key ? "" : key));
    } else {
      setTagFilter((prev) => (prev === key ? "" : key));
    }
  }

  const netPositive = analytics.summary.netPnlUsd >= 0;

  return (
    <div className="trd-subview">
      <div className="trd-subbar trd-journal-toolbar">
        <div className="trd-field-grid trd-journal-filters">
          <label className="trd-field">
            <span>{t("Symbol")}</span>
            <input
              value={symbolFilter}
              onChange={(e) => setSymbolFilter(e.target.value)}
              placeholder={t("All")}
            />
          </label>
          <label className="trd-field">
            <span>{t("Outcome")}</span>
            <select
              value={outcomeFilter}
              onChange={(e) => setOutcomeFilter(e.target.value)}
            >
              <option value="ALL">{t("All outcomes")}</option>
              <option value="CLOSED_WIN">{t("Closed win")}</option>
              <option value="CLOSED_LOSS">{t("Closed loss")}</option>
              <option value="CLOSED_FLAT">{t("Closed flat")}</option>
              <option value="TARGET_HIT">TARGET_HIT</option>
              <option value="STOPPED_OUT">STOPPED_OUT</option>
              <option value="REJECTED">{t("Rejected")}</option>
            </select>
          </label>
          <label className="trd-field">
            <span>{t("Source")}</span>
            <select
              value={sourceFilter}
              onChange={(e) => setSourceFilter(e.target.value)}
              data-testid="journal-source-filter"
            >
              <option value="ALL">{t("All sources")}</option>
              <option value="paper">{t("Paper")}</option>
              <option value="hyperliquid">Hyperliquid</option>
              <option value="trade">Trade Engine</option>
              <option value="solana">Solana</option>
              <option value="csv">CSV</option>
            </select>
          </label>
          <label className="trd-field">
            <span>{t("Tags")}</span>
            <input
              value={tagFilter}
              onChange={(e) => setTagFilter(e.target.value)}
              placeholder={t("Filter tag")}
              data-testid="journal-tag-filter"
            />
          </label>
        </div>

        <div className="trd-toolbar-actions">
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-sync-btn"
            disabled={syncing || core.mode !== "ready"}
            onClick={() => void handleSyncFills()}
          >
            <RefreshCw size={13} className={syncing ? "spin" : ""} />
            {t("Sync fills")}
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-import-btn"
            onClick={() => setImportOpen(true)}
          >
            <Upload size={13} />
            {t("Import CSV")}
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-template-btn"
            onClick={downloadJournalCsvTemplate}
          >
            <Download size={13} />
            {t("Template")}
          </button>
        </div>
      </div>

      {error && (
        <div className="trd-error" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="trd-journal-notice" role="status">
          {notice}
        </div>
      )}

      {/* Tradervue KPI Summary Strip */}
      <div className="trd-kpi-grid" data-testid="journal-kpi-strip">
        <div className="trd-kpi-tile">
          <span>{t("Net PnL")}</span>
          <strong className={`mono ${netPositive ? "wt-pos" : "wt-neg"}`}>
            {fmtUsdSigned(analytics.summary.netPnlUsd)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Win rate")}</span>
          <strong className="mono">
            {analytics.summary.winRatePct.toFixed(1)}% ({analytics.summary.wins}
            W/
            {analytics.summary.losses}L)
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Profit factor")}</span>
          <strong className="mono">
            {analytics.summary.profitFactor === null
              ? "∞"
              : analytics.summary.profitFactor.toFixed(2)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Expectancy")}</span>
          <strong
            className={`mono ${analytics.summary.expectancyUsd >= 0 ? "wt-pos" : "wt-neg"}`}
          >
            {fmtUsdSigned(analytics.summary.expectancyUsd)} (
            {analytics.summary.avgR >= 0 ? "+" : ""}
            {analytics.summary.avgR.toFixed(2)}R)
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Max drawdown")}</span>
          <strong className="mono wt-neg">
            -{fmtUsdAbs(analytics.summary.maxDrawdownUsd)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Fees")}</span>
          <strong className="mono">
            {fmtUsdAbs(analytics.summary.totalFeesUsd)}
          </strong>
        </div>
      </div>

      {/* Equity & Drawdown + Calendar Heatmap */}
      <div className="trd-two-col">
        <section className="trd-card" data-testid="journal-equity-card">
          <header className="trd-card-head">
            <h2>
              <TrendingUp size={15} />
              {t("Equity & drawdown")}
            </h2>
            <span className="subtle mono">
              {analytics.summary.closedCount} {t("closed")}
            </span>
          </header>
          {analytics.equityCurve.length === 0 ? (
            <p className="subtle trd-empty-hint">
              {t("No closed trades in filter yet.")}
            </p>
          ) : (
            <div className="trd-chart-frame">
              <svg
                className="trd-journal-svg"
                viewBox={`0 0 ${equitySvg.width} ${equitySvg.height}`}
                role="img"
                aria-label={t("Equity & drawdown")}
              >
                <line
                  x1={12}
                  x2={equitySvg.width - 12}
                  y1={equitySvg.zeroY}
                  y2={equitySvg.zeroY}
                  stroke="var(--wt-border)"
                  strokeDasharray="3 3"
                />
                <path
                  d={equitySvg.areaPath}
                  fill={netPositive ? "var(--wt-pos)" : "var(--wt-neg)"}
                  fillOpacity={0.14}
                />
                <path
                  d={equitySvg.equityPath}
                  fill="none"
                  stroke={netPositive ? "var(--wt-pos)" : "var(--wt-neg)"}
                  strokeWidth={2}
                />
                <path
                  d={equitySvg.drawdownPath}
                  fill="none"
                  stroke="var(--wt-neg)"
                  strokeOpacity={0.65}
                  strokeDasharray="4 3"
                  strokeWidth={1.3}
                />
              </svg>
              <div className="trd-journal-chart-meta mono">
                <span>
                  {t("Best")}: {fmtUsdSigned(analytics.summary.bestTradeUsd)}
                </span>
                <span>
                  {t("Worst")}: {fmtUsdSigned(analytics.summary.worstTradeUsd)}
                </span>
                <span>
                  {t("Drawdown")}: {analytics.summary.maxDrawdownPct.toFixed(1)}
                  %
                </span>
              </div>
            </div>
          )}
        </section>

        <section className="trd-card" data-testid="journal-calendar-card">
          <header className="trd-card-head">
            <h2>{t("Calendar heatmap")}</h2>
            {selectedDay ? (
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setSelectedDay("")}
              >
                {selectedDay} <X size={11} />
              </button>
            ) : (
              <span className="subtle mono">35d UTC</span>
            )}
          </header>
          <div className="trd-cal-weekdays">
            {["M", "T", "W", "T", "F", "S", "S"].map((d, idx) => (
              <span key={idx}>{d}</span>
            ))}
          </div>
          <div className="trd-cal-grid">
            {analytics.calendarDays.map((day) => {
              const cls =
                day.count === 0
                  ? ""
                  : day.pnlUsd > 0.0001
                    ? "is-pos"
                    : day.pnlUsd < -0.0001
                      ? "is-neg"
                      : "is-flat";
              const active = selectedDay === day.date;
              return (
                <button
                  key={day.date}
                  type="button"
                  className={`trd-cal-cell ${cls}${active ? " is-selected" : ""}`}
                  title={`${day.date} · ${day.count} trades (${day.wins}W/${day.losses}L) · ${fmtUsdSigned(day.pnlUsd)}`}
                  onClick={() =>
                    setSelectedDay((prev) =>
                      prev === day.date ? "" : day.date,
                    )
                  }
                >
                  <span className="trd-cal-day">{day.dayOfMonth}</span>
                  <span className="trd-cal-pnl mono">
                    {day.count > 0 ? fmtCompactCellUsd(day.pnlUsd) : "—"}
                  </span>
                </button>
              );
            })}
          </div>
        </section>
      </div>

      {/* Attribution Breakdown */}
      <section className="trd-card" data-testid="journal-attribution-card">
        <header className="trd-card-head">
          <h2>
            <Tag size={15} />
            {t("Attribution")}
          </h2>
          <div
            className="trd-attr-tabs"
            role="tablist"
            aria-label={t("Attribution")}
          >
            {(
              [
                ["setup", t("Setups")],
                ["tag", t("Tags")],
                ["symbol", t("Symbols")],
                ["source", t("Sources")],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={attrDim === key}
                className={attrDim === key ? "is-selected" : ""}
                onClick={() => setAttrDim(key)}
              >
                {label}
              </button>
            ))}
          </div>
        </header>
        {attrRows.length === 0 ? (
          <p className="subtle trd-empty-hint">
            {t("No attribution buckets yet.")}
          </p>
        ) : (
          <div className="trd-attr-table-wrap">
            <table className="trd-attr-table">
              <thead>
                <tr>
                  <th>{t("Bucket")}</th>
                  <th>{t("Trades")}</th>
                  <th>{t("Win rate")}</th>
                  <th>{t("Avg R")}</th>
                  <th>{t("Profit factor")}</th>
                  <th>{t("Net PnL")}</th>
                </tr>
              </thead>
              <tbody>
                {attrRows.slice(0, 12).map((row) => (
                  <tr
                    key={row.key}
                    onClick={() => handleSelectAttributionRow(row.key)}
                  >
                    <td className="mono">{row.key}</td>
                    <td className="mono">{row.trades}</td>
                    <td className="mono">{row.winRatePct.toFixed(0)}%</td>
                    <td className="mono">
                      {row.avgR >= 0 ? "+" : ""}
                      {row.avgR.toFixed(2)}R
                    </td>
                    <td className="mono">
                      {row.profitFactor === null
                        ? "∞"
                        : row.profitFactor.toFixed(2)}
                    </td>
                    <td
                      className={`mono ${row.netPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                    >
                      {fmtUsdSigned(row.netPnlUsd)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Trade Ledger & Lessons */}
      <div className="trd-two-col">
        <section className="trd-card" data-testid="desk-journal-list">
          <header className="trd-card-head">
            <h2>{t("Trade Journal")}</h2>
            <span className="subtle mono">{visibleEntries.length}</span>
          </header>
          <div className="trd-list">
            {visibleEntries.length === 0 ? (
              <p className="subtle trd-empty-hint">
                {t("No journal entries yet.")}
              </p>
            ) : (
              visibleEntries.map((entry) => {
                const outcomeKind = normalizeJournalEntryOutcome(entry);
                const isEditing = editingId === entry.id;
                return (
                  <div key={entry.id} className="trd-list-row trd-journal-row">
                    <div className="trd-journal-main">
                      <div className="trd-journal-top">
                        <div className="trd-journal-badges">
                          <strong>
                            {entry.symbol} · {entry.side}
                          </strong>
                          <span className="trd-badge">{entry.outcome}</span>
                          {entry.source && (
                            <span className="trd-badge">{entry.source}</span>
                          )}
                          {entry.setupTag && (
                            <span className="trd-badge trd-badge-setup">
                              {entry.setupTag}
                            </span>
                          )}
                        </div>
                        <div className="trd-journal-actions">
                          <span
                            className={`mono ${outcomeKind === "WIN" ? "wt-pos" : outcomeKind === "LOSS" ? "wt-neg" : "subtle"}`}
                          >
                            {fmtUsdSigned(entry.pnlUsd)} (
                            {entry.pnlR >= 0 ? "+" : ""}
                            {entry.pnlR.toFixed(2)}R)
                          </span>
                          <button
                            type="button"
                            className="trade-mini-btn"
                            aria-label={`${t("Edit")} ${entry.symbol} ${entry.id}`}
                            onClick={() =>
                              isEditing
                                ? setEditingId(null)
                                : startEditEntry(entry)
                            }
                          >
                            <Pencil size={12} />
                            {t("Edit")}
                          </button>
                          {onReplayOnChart && (
                            <button
                              type="button"
                              className="trade-mini-btn"
                              aria-label={`${t("Chart")} ${entry.symbol}`}
                              onClick={() =>
                                onReplayOnChart(
                                  entry.venue || "hyperliquid",
                                  entry.symbol,
                                )
                              }
                            >
                              <CandlestickChart size={12} />
                              {t("Chart")}
                            </button>
                          )}
                        </div>
                      </div>
                      <span className="subtle mono">
                        {entry.venue} · {entry.scriptId} · {entry.mode} ·{" "}
                        {entry.entryPrice.toFixed(2)} →{" "}
                        {(entry.exitPrice ?? entry.entryPrice).toFixed(2)} ×{" "}
                        {entry.quantity.toFixed(4)}
                        {(entry.feeUsd ?? 0) > 0
                          ? ` · ${t("Fee")} ${fmtUsdAbs(entry.feeUsd ?? 0)}`
                          : ""}
                      </span>
                      {(entry.tags ?? []).length > 0 && (
                        <div className="trd-tag-row">
                          {(entry.tags ?? []).map((tag) => (
                            <button
                              key={tag}
                              type="button"
                              className="trd-tag-chip"
                              onClick={() =>
                                setTagFilter((prev) =>
                                  prev === tag ? "" : tag,
                                )
                              }
                            >
                              #{tag}
                            </button>
                          ))}
                        </div>
                      )}
                      {(entry.notes || entry.lesson || entry.reason) && (
                        <span className="subtle">
                          {entry.notes || entry.lesson || entry.reason}
                        </span>
                      )}

                      {isEditing && (
                        <div className="trd-journal-edit-box">
                          <div className="trd-field-grid">
                            <label className="trd-field">
                              <span>{t("Setup tag")}</span>
                              <input
                                value={editSetupTag}
                                onChange={(e) =>
                                  setEditSetupTag(e.target.value)
                                }
                                placeholder="vwap-breakout"
                                data-testid="journal-edit-setup"
                              />
                            </label>
                            <label className="trd-field">
                              <span>{t("Tags")}</span>
                              <input
                                value={editTags}
                                onChange={(e) => setEditTags(e.target.value)}
                                placeholder="trend, a-plus"
                                data-testid="journal-edit-tags"
                              />
                            </label>
                          </div>
                          <label className="trd-field">
                            <span>{t("Notes")}</span>
                            <input
                              value={editNotes}
                              onChange={(e) => setEditNotes(e.target.value)}
                              placeholder={t("Execution review note")}
                              data-testid="journal-edit-notes"
                            />
                          </label>
                          <div className="trd-journal-edit-foot">
                            <button
                              type="button"
                              className="trade-mini-btn"
                              onClick={() => setEditingId(null)}
                            >
                              {t("Cancel")}
                            </button>
                            <button
                              type="button"
                              className="trade-mini-btn is-primary"
                              disabled={busy}
                              data-testid="journal-edit-save"
                              onClick={() =>
                                void handleSaveAnnotation(entry.id)
                              }
                            >
                              <Check size={12} />
                              {t("Save")}
                            </button>
                          </div>
                        </div>
                      )}
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </section>

        <section className="trd-card" data-testid="desk-lessons-list">
          <header className="trd-card-head">
            <h2>{t("Lessons & Rules")}</h2>
            <span className="subtle mono">{lessons.length}</span>
          </header>

          <form
            className="trd-lesson-form"
            onSubmit={(e) => void handleAddLesson(e)}
          >
            <div className="trd-field-grid">
              <label className="trd-field">
                <span>{t("Category")}</span>
                <select
                  value={newCategory}
                  onChange={(e) => setNewCategory(e.target.value)}
                >
                  <option value="risk">risk</option>
                  <option value="entry">entry</option>
                  <option value="exit">exit</option>
                  <option value="skeptic">skeptic</option>
                  <option value="quant">quant</option>
                  <option value="macro">macro</option>
                </select>
              </label>
              <label className="trd-field">
                <span>{t("Symbol")}</span>
                <input
                  value={newSymbol}
                  onChange={(e) => setNewSymbol(e.target.value)}
                  placeholder="ALL"
                />
              </label>
            </div>
            <label className="trd-field">
              <span>{t("Rule")}</span>
              <input
                value={newRule}
                onChange={(e) => setNewRule(e.target.value)}
                placeholder={t("Do not chase extended breakouts")}
              />
            </label>
            <button
              type="submit"
              className="trade-mini-btn is-primary"
              disabled={busy || !newRule.trim()}
            >
              <Plus size={13} />
              {t("Add lesson")}
            </button>
          </form>

          <div className="trd-list">
            {lessons.map((lesson) => (
              <div key={lesson.id} className="trd-list-row">
                <div className="trd-journal-main">
                  <strong>
                    [{lesson.category}] {lesson.symbol || "ALL"}
                  </strong>
                  <span>{lesson.rule}</span>
                </div>
                <div className="trd-row-actions">
                  <button
                    type="button"
                    className="trade-mini-btn"
                    disabled={busy}
                    onClick={() => void handleToggleLesson(lesson)}
                  >
                    {lesson.active ? t("Active") : t("Paused")}
                  </button>
                  <button
                    type="button"
                    className="trade-icon-btn"
                    aria-label={`${t("Delete")} ${lesson.rule}`}
                    disabled={busy}
                    onClick={() => void handleDeleteLesson(lesson.id)}
                  >
                    <Trash2 size={13} />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </section>
      </div>

      {importOpen && (
        <Dialog
          title={t("Import CSV")}
          onClose={() => setImportOpen(false)}
          wide
        >
          <form
            className="trd-upload-modal"
            data-testid="journal-csv-modal"
            onSubmit={(e) => void handleImportCSV(e)}
          >
            <div className="trd-upload-grid">
              <label className="trd-upload-field">
                <span>{t("Default venue")}</span>
                <select
                  value={importVenue}
                  onChange={(e) => setImportVenue(e.target.value)}
                  data-testid="journal-csv-venue"
                >
                  <option value="hyperliquid">Hyperliquid</option>
                  <option value="solana">Solana</option>
                  <option value="binance">Binance</option>
                  <option value="bybit">Bybit</option>
                  <option value="coinbase">Coinbase</option>
                  <option value="paper">{t("Paper")}</option>
                </select>
              </label>
              <label className="trd-upload-field">
                <span>{t("Default setup")}</span>
                <input
                  value={importSetupTag}
                  onChange={(e) => setImportSetupTag(e.target.value)}
                  placeholder="vwap-breakout"
                  data-testid="journal-csv-setup"
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Tags")}</span>
                <input
                  value={importTags}
                  onChange={(e) => setImportTags(e.target.value)}
                  placeholder="trend, a-plus"
                  data-testid="journal-csv-tags"
                />
              </label>
            </div>

            <div className="trd-upload-dropzone">
              <div className="trd-upload-drop-head">
                <span className="subtle">
                  {t(
                    "Supports Hyperliquid Fills CSV and Tradervue / broker trade exports",
                  )}
                </span>
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={downloadJournalCsvTemplate}
                >
                  <Download size={12} />
                  {t("Template")}
                </button>
              </div>
              <input
                type="file"
                accept=".csv,.txt"
                aria-label={t("Choose CSV file")}
                onChange={(e) =>
                  void handleCsvFileSelected(e.target.files?.[0])
                }
              />
              <textarea
                rows={7}
                aria-label={t("CSV payload")}
                data-testid="journal-csv-payload"
                placeholder={
                  "time,coin,dir,px,sz,closedPnl,fee,setup,tags,notes\n2026-12-01 10:00:00,BTC-USDC,Close Long,48200.5,0.5,420.25,4.10,vwap-breakout,trend,Open drive"
                }
                value={csvText}
                onChange={(e) => setCsvText(e.target.value)}
              />
            </div>

            <div className="trd-upload-foot">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setImportOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="trade-mini-btn is-primary"
                disabled={busy || !csvText.trim()}
                data-testid="journal-csv-submit"
              >
                {busy ? t("Importing...") : t("Import trades")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </div>
  );
}
