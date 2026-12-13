import {
  useEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { Pin, Settings2, X } from "../../icons";
import { NEWS_REGIONS } from "../../news";
import { TerminalGrid } from "../terminal/TerminalGrid";
import {
  getPaneCatalogEntry,
  getPaneTabs,
  isNewsTradeBridgeKind,
  MIN_PANE_H,
  MIN_PANE_W,
  movePaneOnGrid,
  NEWS_PANE_CATALOG,
  NEWS_TOPIC_OPTIONS,
  resizePaneOnGrid,
  resolveActivePaneTab,
  topicLabelKey,
  type NewsDeskWorkspace,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsPaneTab,
} from "./news-desk-templates";
import { PaneKindIcon } from "./NewsVisualAtoms";
import "./NewsTerminalGrid.css";

const FLUSH_PANE_KINDS = new Set<NewsPaneKind>([
  "heatmap",
  "map",
  "scatter",
  "wire",
  "trade_chart",
  "trade_orderbook",
  "trade_tape",
  "trade_positions",
  "trade_ticket",
]);

const BODY_SCROLL_PANE_KINDS = new Set<NewsPaneKind>([
  "pulse",
  "livetv",
  "breadth",
  "defi",
  "seasonality",
  "study",
  "story",
  "screener",
  "trade_alerts",
]);

const SEAM_PX = 2;
/** Comfortable minimum grid row height (~696px for 24 rows) so smaller laptops scroll cleanly while desktop fits 1 screen. */
const MIN_ROW_PX = 29;

const TAB_ADD_GROUPS: ReadonlyArray<{
  id: "visuals" | "streams" | "markets" | "trading" | "automation";
  label: string;
}> = [
  { id: "visuals", label: "Visuals" },
  { id: "streams", label: "News" },
  { id: "markets", label: "Markets" },
  { id: "trading", label: "Trading" },
  { id: "automation", label: "Tasks" },
];

export interface NewsTerminalGridProps {
  t: (key: string) => string;
  desk: NewsDeskWorkspace;
  watchlistSections: string[];
  renderPaneBody: (pane: NewsPaneInstance) => ReactNode;
  renderPaneControls?: (pane: NewsPaneInstance) => ReactNode;
  onUpdatePanes: (panes: NewsPaneInstance[]) => void;
  onUpdatePane: (instanceId: string, patch: Partial<NewsPaneInstance>) => void;
  onRemovePane: (instanceId: string) => void;
  onAddPaneTab?: (instanceId: string, kind: NewsPaneKind) => void;
  onSelectPaneTab?: (instanceId: string, tabId: string) => void;
  onRemovePaneTab?: (instanceId: string, tabId: string) => void;
}

export function NewsTerminalGrid({
  t,
  desk,
  watchlistSections,
  renderPaneBody,
  renderPaneControls,
  onUpdatePanes,
  onUpdatePane,
  onRemovePane,
  onAddPaneTab,
  onSelectPaneTab,
  onRemovePaneTab,
}: NewsTerminalGridProps) {
  const [maximizedId, setMaximizedId] = useState("");
  const [scopeState, setScopeState] = useState<{
    id: string;
    top: number;
    left: number;
  } | null>(null);
  const [addTabState, setAddTabState] = useState<{
    id: string;
    top: number;
    left: number;
  } | null>(null);
  const scopePopRef = useRef<HTMLDivElement | null>(null);
  const addTabPopRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (scopeState && !desk.panes.some((p) => p.instanceId === scopeState.id)) {
      setScopeState(null);
    }
    if (
      addTabState &&
      !desk.panes.some((p) => p.instanceId === addTabState.id)
    ) {
      setAddTabState(null);
    }
  }, [desk.panes, scopeState, addTabState]);

  useEffect(() => {
    if (!scopeState && !addTabState) return;
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (scopePopRef.current?.contains(target)) return;
      if (addTabPopRef.current?.contains(target)) return;
      setScopeState(null);
      setAddTabState(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setScopeState(null);
        setAddTabState(null);
      }
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [scopeState, addTabState]);

  function openScopePopover(
    e: ReactMouseEvent<HTMLButtonElement>,
    paneId: string,
  ) {
    e.stopPropagation();
    setAddTabState(null);
    if (scopeState?.id === paneId) {
      setScopeState(null);
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 248;
    const left = Math.max(
      8,
      Math.min(window.innerWidth - popW - 8, rect.right - popW),
    );
    const top = Math.max(
      8,
      Math.min(window.innerHeight - 250, rect.bottom + 4),
    );
    setScopeState({ id: paneId, top, left });
  }

  function openAddTabPopover(
    e: ReactMouseEvent<HTMLButtonElement>,
    pane: NewsPaneInstance,
  ) {
    e.stopPropagation();
    setScopeState(null);
    if (addTabState?.id === pane.instanceId) {
      setAddTabState(null);
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 340;
    const left = Math.max(
      8,
      Math.min(window.innerWidth - popW - 8, rect.right - popW),
    );
    const top = Math.max(
      8,
      Math.min(window.innerHeight - 360, rect.bottom + 4),
    );
    setAddTabState({ id: pane.instanceId, top, left });
  }

  const rawScopePane = scopeState
    ? desk.panes.find((p) => p.instanceId === scopeState.id)
    : undefined;
  const scopePane = rawScopePane
    ? resolveActivePaneTab(rawScopePane)
    : undefined;
  const scopeMeta = scopePane ? getPaneCatalogEntry(scopePane.kind) : null;
  const addTabPane = addTabState
    ? desk.panes.find((p) => p.instanceId === addTabState.id)
    : undefined;
  const hasDedicatedMap = desk.panes.some(
    (p) => resolveActivePaneTab(p).kind === "map",
  );

  function resolveDisplayKind(pane: NewsPaneInstance): NewsPaneKind {
    const activeView = resolveActivePaneTab(pane);
    const swappedToMap =
      !hasDedicatedMap &&
      activeView.kind === "heatmap" &&
      activeView.scopeMode === "desk" &&
      (desk.topic === "geo" || desk.topic === "commodities");
    return swappedToMap ? "map" : activeView.kind;
  }

  function resolvePinLabel(activeView: NewsPaneInstance): string {
    if (activeView.scopeMode !== "pinned") return "";
    const meta = getPaneCatalogEntry(activeView.kind);
    const parts: string[] = [];
    if (meta.supportsWatchlistPin && activeView.pinnedWatchlistSection) {
      parts.push(t(activeView.pinnedWatchlistSection));
    } else if (activeView.pinnedTopic) {
      parts.push(t(topicLabelKey(activeView.pinnedTopic)));
    }
    if (activeView.pinnedRegion) {
      parts.push(activeView.pinnedRegion.toUpperCase());
    }
    if (activeView.pinnedLane === "fast") {
      parts.push(t("Fast"));
    }
    return parts.join(" · ");
  }

  return (
    <TerminalGrid<NewsPaneInstance, NewsPaneTab>
      panes={desk.panes}
      t={t}
      minRowPx={MIN_ROW_PX}
      seamPx={SEAM_PX}
      minPaneW={MIN_PANE_W}
      minPaneH={MIN_PANE_H}
      maxGridRows={48}
      mobileStackBreakpoint="900"
      maximizedId={maximizedId}
      onMaximizedIdChange={setMaximizedId}
      viewportClassName="nws-tgrid-viewport"
      viewportTestId="news-terminal-grid"
      getTabs={getPaneTabs}
      getTabId={(tb) => tb.tabId}
      getActiveTab={(pane) => {
        const tabs = getPaneTabs(pane);
        return tabs.find((tb) => tb.tabId === pane.activeTabId) ?? tabs[0];
      }}
      getTabLabel={(pane, tb) => {
        const tabs = getPaneTabs(pane);
        if (tabs.length <= 1) {
          const displayKind = resolveDisplayKind(pane);
          const displayMeta = getPaneCatalogEntry(displayKind);
          return tb.title || t(displayMeta.shortLabel);
        }
        const tbMeta = getPaneCatalogEntry(tb.kind);
        return tb.title || t(tbMeta.shortLabel);
      }}
      getTabTitle={(_, tb) => tb.title || t(getPaneCatalogEntry(tb.kind).label)}
      getHeadTitle={(pane) => {
        const activeView = resolveActivePaneTab(pane);
        const displayMeta = getPaneCatalogEntry(resolveDisplayKind(pane));
        const fullTitle = activeView.title || t(displayMeta.label);
        return `${fullTitle} · ${t("Drag to reorder")}`;
      }}
      getTileClassName={() => "nws-grid-tile"}
      getTileTestId={(pane) => `grid-tile-${pane.instanceId}`}
      getTileDataAttrs={(pane) => ({
        "data-pane-kind": resolveDisplayKind(pane),
        "data-grid-w": pane.w,
        "data-grid-h": pane.h,
      })}
      getHeadTestId={(pane) => `grid-head-${pane.instanceId}`}
      getTabTestId={(pane, tb) => `grid-tab-${pane.instanceId}-${tb.tabId}`}
      getTabCloseTestId={(pane, tb) =>
        `grid-tab-close-${pane.instanceId}-${tb.tabId}`
      }
      getAddTabTestId={(pane) => `grid-add-tab-btn-${pane.instanceId}`}
      getMaximizeTestId={(pane) => `grid-maximize-btn-${pane.instanceId}`}
      getCloseTestId={(pane) => `grid-close-${pane.instanceId}`}
      getBodyTestId={(pane) => `grid-body-${pane.instanceId}`}
      getBodyClassName={(pane) => {
        const displayKind = resolveDisplayKind(pane);
        return `nws-grid-tile-body ${isNewsTradeBridgeKind(displayKind) ? "is-trade-bridge" : ""}`;
      }}
      getResizeTestId={(pane) => `grid-resize-${pane.instanceId}`}
      isPaneFlush={(pane) => FLUSH_PANE_KINDS.has(resolveDisplayKind(pane))}
      isPaneBodyScroll={(pane) =>
        BODY_SCROLL_PANE_KINDS.has(resolveDisplayKind(pane))
      }
      isPaneMenuOpen={(pane) =>
        scopeState?.id === pane.instanceId ||
        addTabState?.id === pane.instanceId
      }
      canClosePane={(_, count) => count > 1}
      renderHeaderLeftExtras={(pane) => {
        const activeView = resolveActivePaneTab(pane);
        if (activeView.scopeMode !== "pinned") return null;
        const pinLabel = resolvePinLabel(activeView);
        return (
          <span
            className="nws-grid-pin-chip"
            data-testid={`grid-scope-chip-${pane.instanceId}`}
          >
            <Pin size={8} aria-hidden="true" />
            {pinLabel || t("Pinned")}
          </span>
        );
      }}
      renderPaneControls={(pane) =>
        renderPaneControls
          ? renderPaneControls(resolveActivePaneTab(pane))
          : null
      }
      renderHeaderRightExtras={(pane) => {
        const activeView = resolveActivePaneTab(pane);
        const meta = getPaneCatalogEntry(activeView.kind);
        const canConfigureScope =
          meta.supportsTopicPin ||
          meta.supportsRegionPin ||
          meta.supportsLanePin ||
          meta.supportsWatchlistPin;
        if (!canConfigureScope) return null;
        const isScopeOpen = scopeState?.id === pane.instanceId;
        const isPinned = activeView.scopeMode === "pinned";
        return (
          <button
            type="button"
            className={`fased-tg-ico-btn ${isScopeOpen || isPinned ? "is-active" : ""}`}
            data-testid={`grid-settings-btn-${pane.instanceId}`}
            title={t("Pane settings")}
            aria-label={t("Pane settings")}
            aria-expanded={isScopeOpen}
            onClick={(e) => openScopePopover(e, pane.instanceId)}
          >
            <Settings2 size={11} aria-hidden="true" />
          </button>
        );
      }}
      renderBody={(pane) => renderPaneBody(resolveActivePaneTab(pane))}
      onCommitPanes={onUpdatePanes}
      onMovePane={movePaneOnGrid}
      onResizePane={resizePaneOnGrid}
      onSelectTab={(pane, tabId) => onSelectPaneTab?.(pane.instanceId, tabId)}
      onRemoveTab={(pane, tb) => onRemovePaneTab?.(pane.instanceId, tb.tabId)}
      onOpenAddTab={onAddPaneTab ? openAddTabPopover : undefined}
      onRemovePane={(pane) => onRemovePane(pane.instanceId)}
      renderOverlays={() => (
        <>
          {scopeState &&
            scopePane &&
            scopeMeta &&
            typeof document !== "undefined" &&
            createPortal(
              <div
                ref={scopePopRef}
                className="nws-grid-scope-pop"
                data-testid={`grid-settings-pop-${scopePane.instanceId}`}
                style={{ top: scopeState.top, left: scopeState.left }}
              >
                <div className="nws-grid-scope-head">
                  <strong>{scopePane.title || t(scopeMeta.label)}</strong>
                  <button
                    type="button"
                    className="fased-tg-ico-btn"
                    aria-label={t("Close")}
                    onClick={() => setScopeState(null)}
                  >
                    <X size={11} aria-hidden="true" />
                  </button>
                </div>

                <div className="nws-bento-pop-sec">
                  <span className="nws-bento-pop-lbl">{t("Scope")}</span>
                  <div className="nws-reader-view-seg" role="group">
                    <button
                      type="button"
                      data-testid="grid-scope-desk"
                      aria-pressed={scopePane.scopeMode !== "pinned"}
                      className={
                        scopePane.scopeMode !== "pinned" ? "is-active" : ""
                      }
                      onClick={() =>
                        onUpdatePane(scopePane.instanceId, {
                          scopeMode: "desk",
                        })
                      }
                    >
                      {t("Follow Desk")}
                    </button>
                    <button
                      type="button"
                      data-testid="grid-scope-pinned"
                      aria-pressed={scopePane.scopeMode === "pinned"}
                      className={
                        scopePane.scopeMode === "pinned" ? "is-active" : ""
                      }
                      onClick={() =>
                        onUpdatePane(scopePane.instanceId, {
                          scopeMode: "pinned",
                          pinnedTopic: scopePane.pinnedTopic ?? desk.topic,
                        })
                      }
                    >
                      {t("Pin Filter")}
                    </button>
                  </div>
                </div>

                {scopePane.scopeMode === "pinned" &&
                  scopeMeta.supportsTopicPin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Topic")}</span>
                      <div className="nws-bento-pop-pills">
                        {NEWS_TOPIC_OPTIONS.map((opt) => (
                          <button
                            key={opt.id}
                            type="button"
                            data-testid={`grid-pin-topic-${opt.id}`}
                            className={`nws-cat-pill ${(scopePane.pinnedTopic ?? desk.topic) === opt.id ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(scopePane.instanceId, {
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

                {scopePane.scopeMode === "pinned" &&
                  scopeMeta.supportsRegionPin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Region")}</span>
                      <div className="nws-bento-pop-pills">
                        <button
                          type="button"
                          className={`nws-cat-pill ${!scopePane.pinnedRegion ? "is-active" : ""}`}
                          onClick={() =>
                            onUpdatePane(scopePane.instanceId, {
                              pinnedRegion: "",
                            })
                          }
                        >
                          {t("All")}
                        </button>
                        {NEWS_REGIONS.map((reg) => (
                          <button
                            key={reg.id}
                            type="button"
                            className={`nws-cat-pill ${scopePane.pinnedRegion === reg.id ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(scopePane.instanceId, {
                                pinnedRegion: reg.id,
                              })
                            }
                          >
                            {t(reg.label)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                {scopePane.scopeMode === "pinned" &&
                  scopeMeta.supportsLanePin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Lane")}</span>
                      <div className="nws-reader-view-seg" role="group">
                        {(
                          [
                            ["", "All"],
                            ["fast", "Fast"],
                            ["broad", "Broad"],
                          ] as const
                        ).map(([val, lbl]) => (
                          <button
                            key={val || "all"}
                            type="button"
                            className={
                              (scopePane.pinnedLane ?? "") === val
                                ? "is-active"
                                : ""
                            }
                            onClick={() =>
                              onUpdatePane(scopePane.instanceId, {
                                pinnedLane: val,
                              })
                            }
                          >
                            {t(lbl)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                {scopePane.scopeMode === "pinned" &&
                  scopeMeta.supportsWatchlistPin && (
                    <div className="nws-bento-pop-sec">
                      <span className="nws-bento-pop-lbl">{t("Section")}</span>
                      <div className="nws-bento-pop-pills">
                        {watchlistSections.map((sec) => (
                          <button
                            key={sec}
                            type="button"
                            className={`nws-cat-pill ${(scopePane.pinnedWatchlistSection ?? "All") === sec ? "is-active" : ""}`}
                            onClick={() =>
                              onUpdatePane(scopePane.instanceId, {
                                scopeMode: "pinned",
                                pinnedWatchlistSection: sec,
                              })
                            }
                          >
                            {t(sec)}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
              </div>,
              document.body,
            )}

          {addTabState &&
            addTabPane &&
            onAddPaneTab &&
            typeof document !== "undefined" &&
            createPortal(
              <div
                ref={addTabPopRef}
                className="nws-grid-addtab-pop"
                data-testid={`grid-add-tab-pop-${addTabPane.instanceId}`}
                style={{ top: addTabState.top, left: addTabState.left }}
              >
                <div className="nws-grid-scope-head">
                  <strong>{t("Add tab to pane")}</strong>
                  <button
                    type="button"
                    className="fased-tg-ico-btn"
                    aria-label={t("Close")}
                    onClick={() => setAddTabState(null)}
                  >
                    <X size={11} aria-hidden="true" />
                  </button>
                </div>
                <div className="nws-grid-addtab-groups">
                  {TAB_ADD_GROUPS.map((grp) => (
                    <div key={grp.id} className="nws-grid-addtab-grp">
                      <span className="nws-bento-pop-lbl">{t(grp.label)}</span>
                      <div className="nws-grid-addtab-grid">
                        {NEWS_PANE_CATALOG.filter(
                          (e) => e.group === grp.id,
                        ).map((entry) => (
                          <button
                            key={entry.kind}
                            type="button"
                            className="nws-grid-addtab-item"
                            data-testid={`grid-add-tab-kind-${entry.kind}`}
                            onClick={() => {
                              onAddPaneTab(addTabPane.instanceId, entry.kind);
                              setAddTabState(null);
                            }}
                          >
                            <PaneKindIcon kind={entry.kind} size={11} />
                            <span>{t(entry.shortLabel)}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              </div>,
              document.body,
            )}
        </>
      )}
    />
  );
}

export default NewsTerminalGrid;
