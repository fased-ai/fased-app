import { useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Pencil, Plus, Send, Sparkles, Trash2 } from "../../icons";
import {
  deleteDeskIdea,
  deleteDeskLesson,
  saveDeskIdea,
  saveDeskLesson,
  type IdeaBias,
  type IdeaRecord,
  type IdeaStatus,
  type LessonRecord,
} from "../../quantlab-desk";
import { CHART_INTERVALS, venueDisplayName } from "../../market-data";
import { Dialog } from "../shared";
import { MarketAssetIcon } from "../shared/MarketAssetIcon";
import {
  computeIdeaRiskReward,
  formatJournalPrice,
} from "./trade-journal-analytics";

const IDEA_STATUS_LABELS: Record<IdeaStatus, string> = {
  watching: "Watching",
  active: "Active",
  played_out: "Played Out",
  invalidated: "Invalidated",
};

const IDEA_VENUES = [
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "bybit",
  "okx",
  "coinbase",
  "yahoo",
];

export function JournalIdeasSection({
  ideas,
  lessons,
  defaultSymbol = "BTC",
  compact = false,
  onChanged,
  onSendIdeaToTicket,
}: {
  ideas: IdeaRecord[];
  lessons: LessonRecord[];
  defaultSymbol?: string;
  compact?: boolean;
  onChanged: () => Promise<void> | void;
  onSendIdeaToTicket?: (idea: IdeaRecord) => void;
}) {
  const core = useCore();
  const { t } = useUI();

  const [statusFilter, setStatusFilter] = useState<"all" | IdeaStatus>("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [modalOpen, setModalOpen] = useState(false);
  const [editingIdeaId, setEditingIdeaId] = useState<string | null>(null);
  const [venue, setVenue] = useState("hyperliquid");
  const [symbol, setSymbol] = useState(defaultSymbol);
  const [bias, setBias] = useState<IdeaBias>("long");
  const [status, setStatus] = useState<IdeaStatus>("watching");
  const [title, setTitle] = useState("");
  const [thesis, setThesis] = useState("");
  const [entryPrice, setEntryPrice] = useState("");
  const [targetPrice, setTargetPrice] = useState("");
  const [invalidationPrice, setInvalidationPrice] = useState("");
  const [timeframe, setTimeframe] = useState("1h");
  const [setupTag, setSetupTag] = useState("");
  const [tagsText, setTagsText] = useState("");
  const [editingScreenshots, setEditingScreenshots] = useState<string[]>([]);
  const [previewShot, setPreviewShot] = useState<{
    title: string;
    src: string;
  } | null>(null);

  // Playbook rules (lessons)
  const [newCategory, setNewCategory] = useState("risk");
  const [newSymbol, setNewSymbol] = useState(defaultSymbol);
  const [newRule, setNewRule] = useState("");

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const filteredIdeas = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return ideas.filter((item) => {
      if (statusFilter !== "all" && item.status !== statusFilter) return false;
      if (!q) return true;
      return (
        item.symbol.toLowerCase().includes(q) ||
        item.title.toLowerCase().includes(q) ||
        (item.thesis || "").toLowerCase().includes(q) ||
        (item.setupTag || "").toLowerCase().includes(q) ||
        (item.tags ?? []).some((tg) => tg.toLowerCase().includes(q))
      );
    });
  }, [ideas, searchQuery, statusFilter]);

  function openNewIdeaModal() {
    setEditingIdeaId(null);
    setVenue("hyperliquid");
    setSymbol(defaultSymbol);
    setBias("long");
    setStatus("watching");
    setTitle("");
    setThesis("");
    setEntryPrice("");
    setTargetPrice("");
    setInvalidationPrice("");
    setTimeframe("1h");
    setSetupTag("");
    setTagsText("");
    setEditingScreenshots([]);
    setError("");
    setModalOpen(true);
  }

  function openEditIdeaModal(item: IdeaRecord) {
    setEditingIdeaId(item.id);
    setVenue(item.venue || "hyperliquid");
    setSymbol(item.symbol || defaultSymbol);
    setBias(item.bias || "long");
    setStatus(item.status || "watching");
    setTitle(item.title || "");
    setThesis(item.thesis || "");
    setEntryPrice(item.entryPrice ? String(item.entryPrice) : "");
    setTargetPrice(item.targetPrice ? String(item.targetPrice) : "");
    setInvalidationPrice(
      item.invalidationPrice ? String(item.invalidationPrice) : "",
    );
    setTimeframe(item.timeframe || "1h");
    setSetupTag(item.setupTag || "");
    setTagsText((item.tags ?? []).join(", "));
    setEditingScreenshots(
      Array.isArray(item.screenshots) ? [...item.screenshots] : [],
    );
    setError("");
    setModalOpen(true);
  }

  async function handleSaveIdea(e: React.FormEvent) {
    e.preventDefault();
    if (!symbol.trim() || busy) return;
    setBusy(true);
    setError("");
    try {
      const tags = tagsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      await saveDeskIdea(core, {
        id: editingIdeaId || undefined,
        venue,
        symbol: symbol.trim(),
        bias,
        status,
        title: title.trim() || `${symbol.trim().toUpperCase()} ${bias}`,
        thesis: thesis.trim(),
        entryPrice: Number(entryPrice) > 0 ? Number(entryPrice) : 0,
        targetPrice: Number(targetPrice) > 0 ? Number(targetPrice) : 0,
        invalidationPrice:
          Number(invalidationPrice) > 0 ? Number(invalidationPrice) : 0,
        timeframe,
        setupTag: setupTag.trim(),
        tags,
        ...(editingScreenshots.length > 0
          ? { screenshots: editingScreenshots }
          : {}),
      });
      setModalOpen(false);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleStatusChange(item: IdeaRecord, nextStatus: IdeaStatus) {
    if (busy || item.status === nextStatus) return;
    setBusy(true);
    setError("");
    try {
      await saveDeskIdea(core, {
        ...item,
        status: nextStatus,
      });
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteIdea(id: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await deleteDeskIdea(core, id);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleAddLesson(e: React.FormEvent) {
    e.preventDefault();
    if (!newRule.trim() || busy) return;
    setBusy(true);
    setError("");
    try {
      await saveDeskLesson(core, {
        category: newCategory,
        symbol: newSymbol.trim().toUpperCase(),
        rule: newRule.trim(),
      });
      setNewRule("");
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleLesson(lesson: LessonRecord) {
    if (busy) return;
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
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteLesson(id: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await deleteDeskLesson(core, id);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  const displayedIdeas = compact ? filteredIdeas.slice(0, 6) : filteredIdeas;

  return (
    <>
      <section className="jrn-section" data-testid="journal-ideas-section">
        <header className="jrn-section-head">
          <div className="jrn-section-title">
            <h2>
              <Sparkles size={15} aria-hidden="true" />
              {t("Ideas & Playbook")}
            </h2>
            <span className="jrn-count-pill mono">{ideas.length}</span>
          </div>
          <div className="jrn-topbar-actions">
            {!compact && (
              <div className="jrn-filter-inline">
                <input
                  type="search"
                  aria-label={t("Filter ideas")}
                  placeholder={t("Search")}
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                />
                <select
                  aria-label={t("Idea status")}
                  value={statusFilter}
                  onChange={(e) =>
                    setStatusFilter(e.target.value as "all" | IdeaStatus)
                  }
                >
                  <option value="all">{t("All")}</option>
                  <option value="watching">{t("Watching")}</option>
                  <option value="active">{t("Active")}</option>
                  <option value="played_out">{t("Played Out")}</option>
                  <option value="invalidated">{t("Invalidated")}</option>
                </select>
              </div>
            )}
            <button
              type="button"
              className="trade-mini-btn is-primary"
              data-testid="journal-new-idea-btn"
              onClick={openNewIdeaModal}
            >
              <Plus size={13} aria-hidden="true" />
              {t("New idea")}
            </button>
          </div>
        </header>

        {error && (
          <div className="trd-error" role="alert">
            {error}
          </div>
        )}

        {displayedIdeas.length === 0 ? (
          <div className="jrn-empty-strip">
            <span>
              {t(
                "Capture trade setups, thesis notes, and entry/target/invalidation levels here, then send them straight to the Trade Ticket.",
              )}
            </span>
          </div>
        ) : (
          <div className="jrn-ideas-grid">
            {displayedIdeas.map((idea) => {
              const rr = computeIdeaRiskReward(
                idea.entryPrice,
                idea.targetPrice,
                idea.invalidationPrice,
                idea.bias,
              );
              const biasCls =
                idea.bias === "short"
                  ? "is-short"
                  : idea.bias === "long"
                    ? "is-long"
                    : "is-neutral";
              return (
                <article
                  key={idea.id}
                  className="jrn-idea-card"
                  data-testid={`journal-idea-card-${idea.id}`}
                >
                  <div className="jrn-idea-head">
                    <div className="jrn-idea-id">
                      <MarketAssetIcon
                        symbol={idea.symbol}
                        venue={idea.venue}
                        size={20}
                      />
                      <strong>{idea.symbol}</strong>
                      <span className={`jrn-side-pill ${biasCls}`}>
                        {idea.bias}
                      </span>
                      {idea.timeframe && (
                        <span className="jrn-count-pill mono">
                          {idea.timeframe}
                        </span>
                      )}
                    </div>
                    <select
                      className="jrn-idea-status-select"
                      aria-label={`${t("Idea status")} ${idea.title}`}
                      value={idea.status}
                      disabled={busy}
                      onChange={(e) =>
                        void handleStatusChange(
                          idea,
                          e.target.value as IdeaStatus,
                        )
                      }
                    >
                      {(
                        [
                          "watching",
                          "active",
                          "played_out",
                          "invalidated",
                        ] as IdeaStatus[]
                      ).map((st) => (
                        <option key={st} value={st}>
                          {t(IDEA_STATUS_LABELS[st])}
                        </option>
                      ))}
                    </select>
                  </div>

                  <h3 className="jrn-idea-title">{idea.title}</h3>
                  {idea.screenshots && idea.screenshots.length > 0 && (
                    <button
                      type="button"
                      className="jrn-idea-shot-btn"
                      data-testid={`journal-idea-shot-${idea.id}`}
                      aria-label={`${t("Preview chart snapshot")} ${idea.title}`}
                      onClick={() =>
                        setPreviewShot({
                          title: idea.title,
                          src: idea.screenshots![0],
                        })
                      }
                    >
                      <img
                        src={idea.screenshots[0]}
                        alt={idea.title}
                        loading="lazy"
                      />
                    </button>
                  )}
                  {idea.thesis && (
                    <p className="jrn-idea-thesis">{idea.thesis}</p>
                  )}

                  {(idea.entryPrice ||
                    idea.targetPrice ||
                    idea.invalidationPrice) && (
                    <div className="jrn-idea-levels mono">
                      <div className="jrn-idea-lvl">
                        <span>{t("Entry")}</span>
                        <strong>
                          {idea.entryPrice
                            ? formatJournalPrice(idea.entryPrice)
                            : "—"}
                        </strong>
                      </div>
                      <div className="jrn-idea-lvl">
                        <span>{t("Target")}</span>
                        <strong className="wt-pos">
                          {idea.targetPrice
                            ? formatJournalPrice(idea.targetPrice)
                            : "—"}
                        </strong>
                      </div>
                      <div className="jrn-idea-lvl">
                        <span>{t("Invalidation")}</span>
                        <strong className="wt-neg">
                          {idea.invalidationPrice
                            ? formatJournalPrice(idea.invalidationPrice)
                            : "—"}
                        </strong>
                      </div>
                      <div className="jrn-idea-lvl">
                        <span>R:R</span>
                        <strong>{rr ? `${rr.toFixed(1)}R` : "—"}</strong>
                      </div>
                    </div>
                  )}

                  {((idea.tags ?? []).length > 0 || idea.setupTag) && (
                    <div className="trd-tag-row">
                      {idea.setupTag && (
                        <span className="trd-badge trd-badge-setup">
                          {idea.setupTag}
                        </span>
                      )}
                      {(idea.tags ?? []).map((tg) => (
                        <span key={tg} className="trd-tag-chip">
                          #{tg}
                        </span>
                      ))}
                    </div>
                  )}

                  <div className="jrn-idea-foot">
                    <span className="subtle">
                      {venueDisplayName(idea.venue || "hyperliquid")}
                    </span>
                    <div className="jrn-row-actions">
                      {onSendIdeaToTicket && (
                        <button
                          type="button"
                          className="trade-mini-btn is-primary"
                          data-testid={`idea-send-ticket-${idea.id}`}
                          onClick={() => onSendIdeaToTicket(idea)}
                        >
                          <Send size={11} aria-hidden="true" />
                          {t("Send to Trade Ticket")}
                        </button>
                      )}
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={`${t("Edit")} ${idea.title}`}
                        title={t("Edit")}
                        onClick={() => openEditIdeaModal(idea)}
                      >
                        <Pencil size={12} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={`${t("Delete")} ${idea.title}`}
                        title={t("Delete")}
                        disabled={busy}
                        onClick={() => void handleDeleteIdea(idea.id)}
                      >
                        <Trash2 size={12} aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      <section className="jrn-section" data-testid="desk-lessons-list">
        <header className="jrn-section-head">
          <div className="jrn-section-title">
            <h2>{t("Lessons & Rules")}</h2>
            <span className="jrn-count-pill mono">{lessons.length}</span>
          </div>
        </header>

        <form
          className="jrn-lesson-bar"
          onSubmit={(e) => void handleAddLesson(e)}
        >
          <label className="jrn-field">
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
          <label className="jrn-field">
            <span>{t("Symbol")}</span>
            <input
              value={newSymbol}
              onChange={(e) => setNewSymbol(e.target.value)}
              placeholder="ALL"
            />
          </label>
          <label className="jrn-field">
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
            <Plus size={13} aria-hidden="true" />
            {t("Add lesson")}
          </button>
        </form>

        {lessons.length === 0 ? (
          <div className="jrn-empty-strip">
            <span>{t("No playbook rules recorded yet.")}</span>
          </div>
        ) : (
          <div className="jrn-lesson-rows">
            {lessons.map((lesson) => (
              <div key={lesson.id} className="jrn-lesson-row">
                <div className="jrn-lesson-text">
                  <span className="jrn-lesson-cat">{lesson.category}</span>
                  <strong className="mono">{lesson.symbol || "ALL"}</strong>
                  <span>{lesson.rule}</span>
                </div>
                <div className="jrn-row-actions">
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
                    className="f-icon-btn"
                    aria-label={`${t("Delete")} ${lesson.rule}`}
                    disabled={busy}
                    onClick={() => void handleDeleteLesson(lesson.id)}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      {modalOpen && (
        <Dialog
          title={editingIdeaId ? t("Edit idea") : t("New idea")}
          onClose={() => setModalOpen(false)}
          wide
        >
          <form
            className="trd-modal-form"
            data-testid="journal-idea-modal"
            onSubmit={(e) => void handleSaveIdea(e)}
          >
            <div className="jrn-drawer-grid">
              <label className="jrn-field">
                <span>{t("Venue")}</span>
                <select
                  value={venue}
                  onChange={(e) => setVenue(e.target.value)}
                >
                  {IDEA_VENUES.map((v) => (
                    <option key={v} value={v}>
                      {venueDisplayName(v)}
                    </option>
                  ))}
                </select>
              </label>
              <label className="jrn-field">
                <span>{t("Symbol")}</span>
                <input
                  value={symbol}
                  onChange={(e) => setSymbol(e.target.value)}
                  placeholder="BTC"
                  required
                  autoFocus
                />
              </label>
              <label className="jrn-field">
                <span>{t("Bias")}</span>
                <select
                  value={bias}
                  onChange={(e) => setBias(e.target.value as IdeaBias)}
                >
                  <option value="long">{t("Long")}</option>
                  <option value="short">{t("Short")}</option>
                  <option value="neutral">{t("Neutral")}</option>
                </select>
              </label>
              <label className="jrn-field">
                <span>{t("Status")}</span>
                <select
                  value={status}
                  onChange={(e) => setStatus(e.target.value as IdeaStatus)}
                >
                  <option value="watching">{t("Watching")}</option>
                  <option value="active">{t("Active")}</option>
                  <option value="played_out">{t("Played Out")}</option>
                  <option value="invalidated">{t("Invalidated")}</option>
                </select>
              </label>
            </div>

            <label className="jrn-field">
              <span>{t("Idea title")}</span>
              <input
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder={t("e.g. BTC reclaim above 4h VWAP")}
                required
              />
            </label>

            <label className="jrn-field">
              <span>{t("Thesis & notes")}</span>
              <textarea
                rows={3}
                value={thesis}
                onChange={(e) => setThesis(e.target.value)}
                placeholder={t(
                  "Context, catalyst, confirmation trigger, and risk plan",
                )}
              />
            </label>

            <div className="jrn-drawer-grid">
              <label className="jrn-field">
                <span>{t("Entry price")}</span>
                <input
                  type="number"
                  step="any"
                  value={entryPrice}
                  onChange={(e) => setEntryPrice(e.target.value)}
                />
              </label>
              <label className="jrn-field">
                <span>{t("Target")}</span>
                <input
                  type="number"
                  step="any"
                  value={targetPrice}
                  onChange={(e) => setTargetPrice(e.target.value)}
                />
              </label>
              <label className="jrn-field">
                <span>{t("Invalidation")}</span>
                <input
                  type="number"
                  step="any"
                  value={invalidationPrice}
                  onChange={(e) => setInvalidationPrice(e.target.value)}
                />
              </label>
              <label className="jrn-field">
                <span>{t("Timeframe")}</span>
                <select
                  value={timeframe}
                  onChange={(e) => setTimeframe(e.target.value)}
                >
                  {CHART_INTERVALS.map((iv) => (
                    <option key={iv} value={iv}>
                      {iv}
                    </option>
                  ))}
                </select>
              </label>
              <label className="jrn-field">
                <span>{t("Setup tag")}</span>
                <input
                  value={setupTag}
                  onChange={(e) => setSetupTag(e.target.value)}
                  placeholder="vwap-reclaim"
                />
              </label>
              <label className="jrn-field">
                <span>{t("Tags")}</span>
                <input
                  value={tagsText}
                  onChange={(e) => setTagsText(e.target.value)}
                  placeholder="swing, catalyst"
                />
              </label>
            </div>

            <div className="trd-modal-actions">
              <button
                type="button"
                className="secondary"
                onClick={() => setModalOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="primary"
                data-testid="journal-idea-save"
                disabled={busy || !symbol.trim()}
              >
                {t("Save")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
      {previewShot && (
        <Dialog
          wide
          title={previewShot.title}
          onClose={() => setPreviewShot(null)}
        >
          <div className="jrn-idea-shot-preview">
            <img src={previewShot.src} alt={previewShot.title} />
          </div>
        </Dialog>
      )}
    </>
  );
}
