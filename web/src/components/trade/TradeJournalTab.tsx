import { useCallback, useEffect, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Plus, Trash2 } from "../../icons";
import {
  deleteDeskLesson,
  formatCurrencyUSD,
  formatDecayStatus,
  formatDeskOutcome,
  formatLessonCategory,
  formatRMultiple,
  getDeskState,
  listDeskJournal,
  listDeskLessons,
  saveDeskLesson,
  type DeskSnapshot,
  type JournalEntry,
  type LessonRecord,
} from "../../quantlab-desk";

const OUTCOME_FILTERS = [
  "",
  "SHADOWED",
  "PENDING_PM",
  "APPROVED",
  "REJECTED_PM",
  "KILLED_BY_SKEPTIC",
  "RISK_REJECTED",
  "BENCHED",
  "CLOSED_WIN",
  "CLOSED_LOSS",
  "CLOSED_FLAT",
] as const;

const LESSON_CATEGORIES = [
  "risk",
  "entry",
  "exit",
  "skeptic",
  "quant",
  "macro",
] as const;

export function TradeJournalTab({ defaultSymbol }: { defaultSymbol: string }) {
  const core = useCore();
  const { t } = useUI();

  const [desk, setDesk] = useState<DeskSnapshot | null>(null);
  const [journal, setJournal] = useState<JournalEntry[]>([]);
  const [lessons, setLessons] = useState<LessonRecord[]>([]);
  const [outcomeFilter, setOutcomeFilter] = useState("");
  const [lessonCat, setLessonCat] = useState("risk");
  const [lessonSymbol, setLessonSymbol] = useState(defaultSymbol || "BTC");
  const [lessonRule, setLessonRule] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const coreRef = useRef(core);
  coreRef.current = core;

  const loadData = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      const [snap, jRes, lRes] = await Promise.all([
        getDeskState(curCore),
        listDeskJournal(curCore, {
          outcome: outcomeFilter || undefined,
          limit: 50,
        }),
        listDeskLessons(curCore, 50),
      ]);
      setDesk(snap);
      setJournal(jRes.journal ?? []);
      setLessons(lRes.lessons ?? []);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load journal"),
      );
    }
  }, [core.mode, core.request, outcomeFilter, t]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  async function onAddLesson(e: React.FormEvent) {
    e.preventDefault();
    if (core.mode !== "ready" || !lessonRule.trim()) return;
    setBusy(true);
    setError("");
    try {
      await saveDeskLesson(core, {
        category: lessonCat,
        symbol: lessonSymbol,
        rule: lessonRule.trim(),
      });
      setLessonRule("");
      await loadData();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Failed to save lesson"));
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteLesson(id: string) {
    if (core.mode !== "ready") return;
    setBusy(true);
    setError("");
    try {
      await deleteDeskLesson(core, id);
      await loadData();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to delete lesson"),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="trd-subview-scroll">
      {error && (
        <div className="trd-banner-error" role="alert">
          {error}
        </div>
      )}

      <div className="trd-two-col">
        <div className="trd-col-stack">
          <section className="trd-pane-card">
            <div className="trd-pane-head">
              <h2>{t("Performance monitor")}</h2>
              <span
                className={`trd-status-text ${desk?.decay.decaying ? "wt-neg" : "wt-pos"}`}
              >
                {t(formatDecayStatus(desk?.decay.status))}
              </span>
            </div>
            <div className="trd-kpi-grid">
              <div className="trd-kpi-tile">
                <span>{t("Closed trades")}</span>
                <strong className="mono">
                  {desk?.decay.closedTrades ?? 0}
                </strong>
              </div>
              <div className="trd-kpi-tile">
                <span>{t("Paper Avg R")}</span>
                <strong className="mono">
                  {formatRMultiple(desk?.decay.paperAvgR ?? 0)}
                </strong>
              </div>
              <div className="trd-kpi-tile">
                <span>{t("Backtest Avg R")}</span>
                <strong className="mono">
                  {desk?.decay?.backtestAvgR != null
                    ? formatRMultiple(desk.decay.backtestAvgR)
                    : "—"}
                </strong>
              </div>
              <div className="trd-kpi-tile">
                <span>{t("Risk blocks")}</span>
                <strong className="mono">
                  {desk?.decay.skepticKills ?? 0}
                </strong>
              </div>
            </div>
            {desk?.decay.summary && (
              <p className="subtle">{desk.decay.summary}</p>
            )}
          </section>

          <section className="trd-pane-card" data-testid="desk-journal-list">
            <div className="trd-pane-head">
              <h2>{t("Trade journal")}</h2>
              <select
                aria-label={t("Outcome")}
                value={outcomeFilter}
                onChange={(e) => setOutcomeFilter(e.target.value)}
              >
                {OUTCOME_FILTERS.map((f) => (
                  <option key={f || "all"} value={f}>
                    {f ? t(formatDeskOutcome(f)) : t("All")}
                  </option>
                ))}
              </select>
            </div>
            <div className="wt-hairline-table">
              {journal.map((entry) => (
                <div className="wt-hairline-row trd-journal-row" key={entry.id}>
                  <div className="trd-journal-main">
                    <div className="trd-pane-head">
                      <strong>
                        {`${entry.symbol} · ${t(entry.mode === "paper" ? "Paper" : "Shadow")}`}
                      </strong>
                      <span className="trade-source-pill">
                        {t(formatDeskOutcome(entry.outcome))}
                      </span>
                    </div>
                    <div className="subtle mono">
                      {`${t("Score")} ${entry.score.toFixed(1)} · ${t("Risk")} ${formatCurrencyUSD(entry.riskUsd)} · PnL ${formatCurrencyUSD(entry.pnlUsd)} (${formatRMultiple(entry.pnlR)})`}
                    </div>
                    {entry.reason && (
                      <div className="subtle">{entry.reason}</div>
                    )}
                    {entry.outcome === "CLOSED_LOSS" && (
                      <div className="trd-inline-actions">
                        <button
                          type="button"
                          className="trade-mini-btn"
                          onClick={() => {
                            setLessonCat("risk");
                            setLessonSymbol(entry.symbol);
                            setLessonRule(
                              entry.reason ||
                                `${entry.symbol} closed loss (${formatRMultiple(entry.pnlR)})`,
                            );
                          }}
                        >
                          {t("Save lesson")}
                        </button>
                      </div>
                    )}
                  </div>
                </div>
              ))}
              {journal.length === 0 && (
                <p className="subtle">{t("No journal entries")}</p>
              )}
            </div>
          </section>
        </div>

        <div className="trd-col-stack">
          <section className="trd-pane-card" data-testid="desk-lessons-list">
            <div className="trd-pane-head">
              <div className="trd-pane-title-row">
                <h2>{t("Lessons")}</h2>
                <span className="f-tab-count mono">{lessons.length}</span>
              </div>
            </div>

            <form
              className="wt-form-stack"
              onSubmit={(e) => void onAddLesson(e)}
            >
              <div className="trd-field-grid">
                <label className="wt-field">
                  <span>{t("Category")}</span>
                  <select
                    aria-label={t("Category")}
                    value={lessonCat}
                    onChange={(e) => setLessonCat(e.target.value)}
                  >
                    {LESSON_CATEGORIES.map((c) => (
                      <option key={c} value={c}>
                        {t(formatLessonCategory(c))}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="wt-field">
                  <span>{t("Symbol")}</span>
                  <input
                    aria-label={t("Symbol")}
                    value={lessonSymbol}
                    onChange={(e) =>
                      setLessonSymbol(e.target.value.toUpperCase())
                    }
                  />
                </label>
              </div>
              <label className="wt-field">
                <span>{t("Rule")}</span>
                <input
                  aria-label={t("Rule")}
                  value={lessonRule}
                  onChange={(e) => setLessonRule(e.target.value)}
                />
              </label>
              <div>
                <button
                  type="submit"
                  className="wt-btn-rose-sm"
                  disabled={busy || !lessonRule.trim() || core.mode !== "ready"}
                >
                  <Plus size={13} aria-hidden="true" />
                  <span>{t("Add lesson")}</span>
                </button>
              </div>
            </form>

            <div className="wt-hairline-table">
              {lessons.map((l) => (
                <div className="wt-hairline-row" key={l.id}>
                  <div>
                    <strong>
                      {l.symbol
                        ? `${t(formatLessonCategory(l.category))} · ${l.symbol}`
                        : t(formatLessonCategory(l.category))}
                    </strong>
                    <div className="subtle">{l.rule}</div>
                  </div>
                  <button
                    type="button"
                    className="icon-button"
                    aria-label={`${t("Delete")} ${l.rule}`}
                    disabled={busy}
                    onClick={() => void onDeleteLesson(l.id)}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </div>
              ))}
              {lessons.length === 0 && (
                <p className="subtle">{t("No lessons saved yet")}</p>
              )}
            </div>
          </section>
        </div>
      </div>
    </div>
  );
}
