import {
  journalModes,
  classifyJournalEntryMode,
  type JournalScopeMode,
} from "./trade-journal-analytics";
import { useReducer, useEffect, useCallback, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { Pause, Play, RefreshCw, Zap } from "../../icons";

import { listDeskJournal, type JournalEntry } from "../../quantlab-desk";
import {
  activateUniversalTask,
  isHubDraft,
  listUniversalTasks,
  pauseUniversalTask,
  runUniversalTaskNow,
} from "../../tasks";

import { useMarketPaneVisible } from "../../stream-store";

// Each mounted activity pane owns one request. A refresh retires its predecessor.
function useActivityRows<T>(
  load: (core: ReturnType<typeof useCore>, signal: AbortSignal) => Promise<T[]>,
) {
  const core = useCore();
  const visible = useMarketPaneVisible();
  const [page, setPage] = useState<{ load: typeof load; rows: T[] }>();
  const [revision, refresh] = useReducer((v: number) => v + 1, 0);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!visible || core.mode !== "ready") return;
    const ctrl = new AbortController();
    void load(core, ctrl.signal).then(
      (next) => {
        if (ctrl.signal.aborted) return;
        setPage({ load, rows: next });
        setFailed(false);
      },
      () => {
        if (!ctrl.signal.aborted) setFailed(true);
      },
    );
    return () => ctrl.abort();
  }, [core, visible, revision, load]);
  return { rows: page?.load === load ? page.rows : [], refresh, failed };
}
const tradingTasks = (core: ReturnType<typeof useCore>, signal: AbortSignal) =>
  listUniversalTasks(core, { goal: "trading", limit: 30 }, signal);
export function TradeJournalPane({
  onReplay,
}: {
  onReplay: (entry: JournalEntry) => void;
}) {
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const [journalFilter, setJournalFilter] = useState<JournalScopeMode>("all");
  const recentJournal = useCallback(
    async (core: ReturnType<typeof useCore>, signal: AbortSignal) =>
      (await listDeskJournal(core, { limit: 20, mode: journalFilter }, signal))
        .journal ?? [],
    [journalFilter],
  );
  const {
    rows: filteredJournal,
    refresh,
    failed,
  } = useActivityRows(recentJournal);
  return (
    <div
      className="trd-bridge-pane trd-bridge-stack"
      data-testid="trade-bridge-pane-journal"
    >
      <div className="trd-bridge-bar">
        <div className="trd-bridge-seg" role="group" aria-label={t("Filter")}>
          {(Object.keys(journalModes) as JournalScopeMode[]).map((f) => (
            <button
              key={f}
              type="button"
              aria-pressed={journalFilter === f}
              className={journalFilter === f ? "is-active" : ""}
              onClick={() => setJournalFilter(f)}
            >
              {t(journalModes[f])}
            </button>
          ))}
        </div>
        <div className="trd-bridge-bar-right">
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh")}
            onClick={refresh}
          >
            <RefreshCw size={12} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            onClick={() => navigate("journal")}
          >
            {t("Journal")}
          </button>
        </div>
      </div>
      <div className="trd-bridge-list">
        {failed && <p role="alert">{t("Update failed")}</p>}
        {filteredJournal.map((entry) => {
          const pnl = entry.pnlUsd ?? 0;
          return (
            <button
              key={entry.id}
              type="button"
              className="trd-bridge-row is-clickable"
              onClick={() => onReplay(entry)}
            >
              <span className="trd-bridge-row-main">
                <strong className="f-mono">{entry.symbol}</strong>
                <span
                  className={`trd-bridge-tag ${entry.side === "short" || entry.side === "sell" ? "is-bear" : "is-bull"}`}
                >
                  {entry.side.toUpperCase()}
                </span>
                <span className="trd-bridge-tag">
                  {t(journalModes[classifyJournalEntryMode(entry)])}
                </span>
              </span>
              <span className={`f-mono ${pnl >= 0 ? "wt-pos" : "wt-neg"}`}>
                {pnl >= 0 ? "+" : "-"}${Math.abs(pnl).toFixed(2)}
              </span>
            </button>
          );
        })}
        {!failed && filteredJournal.length === 0 && (
          <p className="subtle trd-rpanel-msg">{t("None")}</p>
        )}
      </div>
    </div>
  );
}

export function TradeTasksPane() {
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const [busy, setBusy] = useState(false);
  const [actionFailed, setActionFailed] = useState(false);
  async function perform(action: () => Promise<unknown>) {
    if (busy) return;
    setBusy(true);
    setActionFailed(false);
    try {
      await action();
    } catch {
      setActionFailed(true);
    } finally {
      refresh();
      setBusy(false);
    }
  }
  const { rows: tasks, refresh, failed } = useActivityRows(tradingTasks);
  return (
    <div
      className="trd-bridge-pane trd-bridge-stack"
      data-testid="trade-bridge-pane-tasks"
    >
      <div className="trd-bridge-bar">
        <span className="subtle f-mono">
          {tasks.filter((tk) => tk.status === "active").length}/{tasks.length}{" "}
          {t("Active")}
        </span>
        <div className="trd-bridge-bar-right">
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh")}
            onClick={refresh}
          >
            <RefreshCw size={12} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            onClick={() => navigate("tasks")}
          >
            {t("Tasks")}
          </button>
        </div>
      </div>
      <div className="trd-bridge-list">
        {(failed || actionFailed) && <p role="alert">{t("Update failed")}</p>}
        {tasks.slice(0, 16).map((tk) => {
          if (isHubDraft(tk))
            return (
              <button
                key={tk.id}
                className="trd-bridge-row"
                onClick={() => navigate("tasks")}
              >
                {tk.name} · {t("Review in Tasks")}
              </button>
            );
          const isActive = tk.status === "active";

          return (
            <div key={tk.id} className="trd-bridge-row">
              <div className="trd-bridge-row-col">
                <strong>{tk.name}</strong>
                <small className="subtle f-mono">
                  {tk.status} · {tk.scheduleKind ?? "event"}
                </small>
              </div>
              <div className="trd-bridge-bar-right">
                <button
                  type="button"
                  className="icon-button"
                  disabled={busy}
                  title={t("Run now")}
                  aria-label={t("Run now")}
                  onClick={() =>
                    void perform(() => runUniversalTaskNow(core, tk.id))
                  }
                >
                  <Zap size={12} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="icon-button"
                  disabled={busy}
                  title={isActive ? t("Pause") : t("Resume")}
                  aria-label={isActive ? t("Pause") : t("Resume")}
                  onClick={() =>
                    void perform(() =>
                      (isActive ? pauseUniversalTask : activateUniversalTask)(
                        core,
                        tk.id,
                      ),
                    )
                  }
                >
                  {isActive ? (
                    <Pause size={12} aria-hidden="true" />
                  ) : (
                    <Play size={12} aria-hidden="true" />
                  )}
                </button>
              </div>
            </div>
          );
        })}
        {!failed && tasks.length === 0 && (
          <p className="subtle trd-rpanel-msg">
            {t("No trading tasks yet")} ·{" "}
            <button
              type="button"
              className="trade-mini-btn"
              onClick={() => navigate("tasks")}
            >
              {t("Tasks")}
            </button>
          </p>
        )}
      </div>
    </div>
  );
}
