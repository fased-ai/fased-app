import {
  useEffect,
  useRef,
  useState,
  type DragEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import {
  GripHorizontal,
  Link2,
  Maximize2,
  Minimize2,
  Pin,
  Settings2,
  X,
} from "../../icons";
import { NEWS_REGIONS } from "../../news";
import {
  getPaneCatalogEntry,
  NEWS_TOPIC_OPTIONS,
  snapColSpan,
  snapRowSpan,
  topicLabelKey,
  VALID_COL_SPANS,
  VALID_ROW_SPANS,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsTopicKey,
  type PaneColSpan,
  type PaneRowSpan,
} from "./news-desk-templates";
import { PaneKindIcon } from "./NewsVisualAtoms";

export interface NewsBentoGridProps {
  t: (key: string) => string;
  deskTopic: NewsTopicKey;
  panes: NewsPaneInstance[];
  watchlistSections: string[];
  renderPaneBody: (pane: NewsPaneInstance) => ReactNode;
  onReorder: (fromId: string, toId: string) => void;
  onResize: (
    instanceId: string,
    colSpan: PaneColSpan,
    rowSpan: PaneRowSpan,
  ) => void;
  onUpdatePane: (instanceId: string, patch: Partial<NewsPaneInstance>) => void;
  onRemovePane: (instanceId: string) => void;
}

export function NewsBentoGrid({
  t,
  deskTopic,
  panes,
  watchlistSections,
  renderPaneBody,
  onReorder,
  onResize,
  onUpdatePane,
  onRemovePane,
}: NewsBentoGridProps) {
  const gridRef = useRef<HTMLDivElement | null>(null);
  const [draggingId, setDraggingId] = useState("");
  const [dragOverId, setDragOverId] = useState("");
  const [maximizedId, setMaximizedId] = useState("");
  const [settingsId, setSettingsId] = useState("");
  const [resizingState, setResizingState] = useState<{
    id: string;
    colSpan: PaneColSpan;
    rowSpan: PaneRowSpan;
  } | null>(null);

  useEffect(() => {
    if (!maximizedId && !settingsId) return;
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        if (settingsId) setSettingsId("");
        else if (maximizedId) setMaximizedId("");
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [maximizedId, settingsId]);

  // If maximized card was removed, clear maximizedId.
  useEffect(() => {
    if (maximizedId && !panes.some((p) => p.instanceId === maximizedId)) {
      setMaximizedId("");
    }
  }, [maximizedId, panes]);

  function handleDragStart(e: DragEvent<HTMLDivElement>, id: string) {
    setDraggingId(id);
    e.dataTransfer.effectAllowed = "move";
    try {
      e.dataTransfer.setData("text/plain", id);
    } catch {}
  }

  function handleDragOver(e: DragEvent<HTMLDivElement>, targetId: string) {
    if (!draggingId || draggingId === targetId) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "move";
    if (dragOverId !== targetId) setDragOverId(targetId);
  }

  function handleDrop(e: DragEvent<HTMLDivElement>, targetId: string) {
    e.preventDefault();
    const sourceId = draggingId || e.dataTransfer.getData("text/plain");
    if (sourceId && sourceId !== targetId) {
      onReorder(sourceId, targetId);
    }
    setDraggingId("");
    setDragOverId("");
  }

  function handleDragEnd() {
    setDraggingId("");
    setDragOverId("");
  }

  function startCornerResize(
    e: ReactPointerEvent<HTMLButtonElement>,
    pane: NewsPaneInstance,
  ) {
    e.preventDefault();
    e.stopPropagation();
    const target = e.currentTarget;
    try {
      target.setPointerCapture(e.pointerId);
    } catch {}

    const gridWidth = gridRef.current?.getBoundingClientRect().width ?? 1200;
    const colUnitPx = Math.max(60, gridWidth / 12);
    const rowUnitPx = 220;
    const startX = e.clientX;
    const startY = e.clientY;
    const startCols = pane.colSpan;
    const startRows = pane.rowSpan;
    let latestCol: PaneColSpan = startCols;
    let latestRow: PaneRowSpan = startRows;

    setResizingState({
      id: pane.instanceId,
      colSpan: startCols,
      rowSpan: startRows,
    });

    function onMove(ev: PointerEvent) {
      const dx = ev.clientX - startX;
      const dy = ev.clientY - startY;
      const nextCol = snapColSpan(startCols + dx / colUnitPx);
      const nextRow = snapRowSpan(startRows + dy / rowUnitPx);
      if (nextCol !== latestCol || nextRow !== latestRow) {
        latestCol = nextCol;
        latestRow = nextRow;
        setResizingState({
          id: pane.instanceId,
          colSpan: nextCol,
          rowSpan: nextRow,
        });
      }
    }

    function onUp() {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onUp);
      setResizingState(null);
      if (latestCol !== startCols || latestRow !== startRows) {
        onResize(pane.instanceId, latestCol, latestRow);
      }
    }

    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
  }

  const visiblePanes = maximizedId
    ? panes.filter((p) => p.instanceId === maximizedId)
    : panes;

  return (
    <div
      ref={gridRef}
      className={`nws-bento-grid ${maximizedId ? "has-maximized" : ""}`}
      data-testid="news-bento-grid"
    >
      {visiblePanes.map((pane) => {
        const meta = getPaneCatalogEntry(pane.kind);
        const swappedToMap =
          pane.kind === "heatmap" &&
          pane.scopeMode === "desk" &&
          (deskTopic === "geo" || deskTopic === "commodities");
        const displayKind: NewsPaneKind = swappedToMap ? "map" : pane.kind;
        const displayMeta = swappedToMap ? getPaneCatalogEntry("map") : meta;
        const isMaximized = maximizedId === pane.instanceId;
        const isResizing = resizingState?.id === pane.instanceId;
        const activeCol = isMaximized
          ? 12
          : isResizing
            ? resizingState.colSpan
            : pane.colSpan;
        const activeRow = isMaximized
          ? 3
          : isResizing
            ? resizingState.rowSpan
            : pane.rowSpan;
        const isSettingsOpen = settingsId === pane.instanceId;
        const isPinned = pane.scopeMode === "pinned";
        const displayTitle = pane.title || t(displayMeta.shortLabel);
        const fullTitle = pane.title || t(displayMeta.label);

        const pinBadgeParts: string[] = [];
        if (isPinned) {
          if (meta.supportsWatchlistPin && pane.pinnedWatchlistSection) {
            pinBadgeParts.push(t(pane.pinnedWatchlistSection));
          } else if (meta.supportsVenuePin && pane.pinnedPredVenue) {
            pinBadgeParts.push(
              pane.pinnedPredVenue === "polymarket" ? "Polymarket" : "Kalshi",
            );
          } else if (pane.pinnedTopic) {
            pinBadgeParts.push(t(topicLabelKey(pane.pinnedTopic)));
          }
          if (pane.pinnedRegion) {
            pinBadgeParts.push(pane.pinnedRegion.toUpperCase());
          }
          if (pane.pinnedLane === "fast") {
            pinBadgeParts.push(t("Fast"));
          }
        }
        const pinShortText =
          pinBadgeParts.length > 0 ? pinBadgeParts.join(" · ") : t("Pinned");
        const scopeTooltip = isPinned
          ? `${t("Pinned")}: ${pinShortText}`
          : t("Following desk topic — click to pin");

        const canConfigureScope =
          meta.supportsTopicPin ||
          meta.supportsRegionPin ||
          meta.supportsLanePin ||
          meta.supportsWatchlistPin ||
          meta.supportsVenuePin;

        return (
          <div
            key={pane.instanceId}
            data-testid={`bento-card-${pane.instanceId}`}
            data-pane-kind={pane.kind}
            data-col-span={activeCol}
            data-row-span={activeRow}
            onDragOver={(e) => handleDragOver(e, pane.instanceId)}
            onDrop={(e) => handleDrop(e, pane.instanceId)}
            onDragEnd={handleDragEnd}
            className={[
              "nws-bento-card",
              `is-col-${activeCol}`,
              `is-row-${activeRow}`,
              isMaximized ? "is-maximized" : "",
              draggingId === pane.instanceId ? "is-dragging" : "",
              dragOverId === pane.instanceId ? "is-drag-over" : "",
              isResizing ? "is-resizing" : "",
            ]
              .filter(Boolean)
              .join(" ")}
          >
            <div className="nws-bento-bar">
              <div
                className="nws-bento-bar-left"
                data-testid={`bento-drag-${pane.instanceId}`}
                draggable={!isMaximized && !isSettingsOpen}
                onDragStart={(e) => handleDragStart(e, pane.instanceId)}
                title={`${fullTitle} · ${t("Drag to reorder")}`}
              >
                <GripHorizontal
                  size={11}
                  className="nws-bento-grip"
                  aria-hidden="true"
                />
                <span className="nws-bento-ico" title={fullTitle}>
                  <PaneKindIcon kind={displayKind} size={12} />
                </span>
                <span className="nws-bento-title" title={fullTitle}>
                  {displayTitle}
                </span>
                {canConfigureScope && (
                  <button
                    type="button"
                    className={`nws-bento-scope-chip f-mono ${isPinned ? "is-pinned" : "is-icon-only"}`}
                    data-testid={`bento-scope-chip-${pane.instanceId}`}
                    title={scopeTooltip}
                    aria-label={scopeTooltip}
                    onClick={() =>
                      setSettingsId((prev) =>
                        prev === pane.instanceId ? "" : pane.instanceId,
                      )
                    }
                  >
                    {isPinned ? (
                      <>
                        <Pin size={10} aria-hidden="true" />
                        <span>{pinShortText}</span>
                      </>
                    ) : (
                      <Link2 size={11} aria-hidden="true" />
                    )}
                  </button>
                )}
              </div>

              <div className="nws-bento-bar-actions">
                <button
                  type="button"
                  className={`nws-bento-act-btn ${isSettingsOpen ? "is-active" : ""}`}
                  data-testid={`bento-settings-btn-${pane.instanceId}`}
                  title={t("Pane settings")}
                  aria-label={`${t("Pane settings")} ${displayTitle}`}
                  aria-expanded={isSettingsOpen}
                  onClick={() =>
                    setSettingsId((prev) =>
                      prev === pane.instanceId ? "" : pane.instanceId,
                    )
                  }
                >
                  <Settings2 size={12} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="nws-bento-act-btn"
                  data-testid={`bento-maximize-${pane.instanceId}`}
                  title={isMaximized ? t("Restore") : t("Maximize")}
                  aria-label={`${isMaximized ? t("Restore") : t("Maximize")} ${displayTitle}`}
                  onClick={() =>
                    setMaximizedId((prev) =>
                      prev === pane.instanceId ? "" : pane.instanceId,
                    )
                  }
                >
                  {isMaximized ? (
                    <Minimize2 size={12} aria-hidden="true" />
                  ) : (
                    <Maximize2 size={12} aria-hidden="true" />
                  )}
                </button>
                {panes.length > 1 && !isMaximized && (
                  <button
                    type="button"
                    className="nws-bento-act-btn"
                    data-testid={`bento-remove-${pane.instanceId}`}
                    title={t("Remove pane")}
                    aria-label={`${t("Remove pane")} ${displayTitle}`}
                    onClick={() => onRemovePane(pane.instanceId)}
                  >
                    <X size={12} aria-hidden="true" />
                  </button>
                )}
              </div>

              {isSettingsOpen && (
                <div
                  className="nws-bento-popover"
                  data-testid={`bento-settings-pop-${pane.instanceId}`}
                >
                  {canConfigureScope && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Scope")}</span>
                      <div className="nws-reader-view-seg" role="group">
                        <button
                          type="button"
                          data-testid="bento-scope-desk"
                          aria-pressed={pane.scopeMode === "desk"}
                          className={
                            pane.scopeMode === "desk" ? "is-active" : ""
                          }
                          onClick={() =>
                            onUpdatePane(pane.instanceId, {
                              scopeMode: "desk",
                              pinnedTopic: undefined,
                              pinnedRegion: undefined,
                              pinnedLane: undefined,
                              pinnedWatchlistSection: undefined,
                              pinnedPredVenue: undefined,
                            })
                          }
                        >
                          {t("Follow Desk")}
                        </button>
                        <button
                          type="button"
                          data-testid="bento-scope-pinned"
                          aria-pressed={pane.scopeMode === "pinned"}
                          className={
                            pane.scopeMode === "pinned" ? "is-active" : ""
                          }
                          onClick={() =>
                            onUpdatePane(pane.instanceId, {
                              scopeMode: "pinned",
                              pinnedTopic: pane.pinnedTopic ?? deskTopic,
                            })
                          }
                        >
                          {t("Pin Filter")}
                        </button>
                      </div>
                    </div>
                  )}

                  {pane.scopeMode === "pinned" && meta.supportsTopicPin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Topic")}</span>
                      <div className="nws-bento-pop-pills">
                        {NEWS_TOPIC_OPTIONS.map((opt) => (
                          <button
                            key={opt.id}
                            type="button"
                            data-testid={`bento-pin-topic-${opt.id}`}
                            className={`nws-cat-pill ${(pane.pinnedTopic ?? deskTopic) === opt.id ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(pane.instanceId, {
                                scopeMode: "pinned",
                                pinnedTopic: opt.id,
                              })
                            }
                          >
                            {t(opt.label)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {pane.scopeMode === "pinned" && meta.supportsRegionPin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Regions")}</span>
                      <div className="nws-bento-pop-pills">
                        {NEWS_REGIONS.map((rg) => (
                          <button
                            key={rg.id || "all"}
                            type="button"
                            className={`nws-cat-pill ${(pane.pinnedRegion ?? "") === rg.id ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(pane.instanceId, {
                                scopeMode: "pinned",
                                pinnedRegion: rg.id || undefined,
                              })
                            }
                          >
                            {rg.id ? rg.label : t("All")}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {pane.scopeMode === "pinned" && meta.supportsLanePin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Lane")}</span>
                      <div className="nws-bento-pop-pills">
                        {(
                          [
                            ["", "All"],
                            ["fast", "Fast"],
                          ] as const
                        ).map(([ln, lbl]) => (
                          <button
                            key={ln || "all"}
                            type="button"
                            className={`nws-cat-pill ${(pane.pinnedLane ?? "") === ln ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(pane.instanceId, {
                                scopeMode: "pinned",
                                pinnedLane: ln || undefined,
                              })
                            }
                          >
                            {t(lbl)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {pane.scopeMode === "pinned" && meta.supportsWatchlistPin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">
                        {t("Watchlist")}
                      </span>
                      <div className="nws-bento-pop-pills">
                        {watchlistSections.map((sec) => (
                          <button
                            key={sec}
                            type="button"
                            className={`nws-cat-pill ${(pane.pinnedWatchlistSection ?? "All") === sec ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(pane.instanceId, {
                                scopeMode: "pinned",
                                pinnedWatchlistSection:
                                  sec === "All" ? undefined : sec,
                              })
                            }
                          >
                            {sec === "All" ? t("All") : t(sec)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {pane.scopeMode === "pinned" && meta.supportsVenuePin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Venue")}</span>
                      <div className="nws-bento-pop-pills">
                        {(
                          [
                            ["", "All"],
                            ["polymarket", "Polymarket"],
                            ["kalshi", "Kalshi"],
                          ] as const
                        ).map(([v, lbl]) => (
                          <button
                            key={v || "all"}
                            type="button"
                            className={`nws-cat-pill ${(pane.pinnedPredVenue ?? "") === v ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(pane.instanceId, {
                                scopeMode: "pinned",
                                pinnedPredVenue: v || undefined,
                              })
                            }
                          >
                            {v ? lbl : t(lbl)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  <div className="nws-bento-pop-sec">
                    <span className="nws-bento-pop-lbl">{t("Width")}</span>
                    <div className="nws-bento-pop-pills f-mono">
                      {VALID_COL_SPANS.map((cols) => (
                        <button
                          key={cols}
                          type="button"
                          data-testid={`bento-width-${cols}`}
                          className={`nws-cat-pill ${pane.colSpan === cols ? "is-active" : ""}`}
                          onClick={() =>
                            onResize(pane.instanceId, cols, pane.rowSpan)
                          }
                        >
                          {`${Math.round((cols / 12) * 100)}%`}
                        </button>
                      ))}
                    </div>
                  </div>

                  <div className="nws-bento-pop-sec">
                    <span className="nws-bento-pop-lbl">{t("Height")}</span>
                    <div className="nws-bento-pop-pills f-mono">
                      {VALID_ROW_SPANS.map((rows) => (
                        <button
                          key={rows}
                          type="button"
                          data-testid={`bento-height-${rows}`}
                          className={`nws-cat-pill ${pane.rowSpan === rows ? "is-active" : ""}`}
                          onClick={() =>
                            onResize(pane.instanceId, pane.colSpan, rows)
                          }
                        >
                          {`${rows}x`}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
              )}
            </div>

            <div className="nws-bento-body">{renderPaneBody(pane)}</div>

            {!isMaximized && (
              <button
                type="button"
                className="nws-bento-resize-handle"
                data-testid={`bento-resize-${pane.instanceId}`}
                aria-label={`${t("Resize pane")} ${displayTitle}`}
                title={t("Drag corner to resize")}
                onPointerDown={(e) => startCornerResize(e, pane)}
              />
            )}
          </div>
        );
      })}
    </div>
  );
}
