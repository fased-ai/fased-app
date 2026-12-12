import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MutableRefObject,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import {
  DockviewReact,
  type DockviewApi,
  type DockviewReadyEvent,
  type DockviewTheme,
  type IDockviewHeaderActionsProps,
  type IDockviewPanelHeaderProps,
  type IDockviewPanelProps,
  type IWatermarkPanelProps,
  type SerializedDockview,
} from "dockview-react";
import "dockview-react/dist/styles/dockview.css";
import {
  Maximize2,
  Minimize2,
  Pin,
  Plus,
  RotateCcw,
  Settings2,
  X,
} from "../../icons";
import { NEWS_REGIONS } from "../../news";
import {
  COCKPIT_DOCK_LAYOUT_PREFIX,
  getPaneCatalogEntry,
  NEWS_DESK_TEMPLATES,
  NEWS_TOPIC_OPTIONS,
  topicLabelKey,
  type CockpitColumnSpec,
  type NewsDeskWorkspace,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsTopicKey,
} from "./news-desk-templates";
import "./NewsCockpitDock.css";

export type PaneDotTone = "bull" | "bear" | "accent" | "warn" | "muted";

export interface NewsCockpitHandle {
  addPane: (pane: NewsPaneInstance) => void;
  focusKind: (kind: NewsPaneKind) => void;
  removePane: (instanceId: string) => void;
}

interface CockpitContextValue {
  t: (key: string) => string;
  deskTopic: NewsTopicKey;
  panesById: Map<string, NewsPaneInstance>;
  watchlistSections: string[];
  renderPaneBody: (pane: NewsPaneInstance) => ReactNode;
  renderPaneControls?: (pane: NewsPaneInstance) => ReactNode;
  getPaneDotTone?: (pane: NewsPaneInstance) => PaneDotTone;
  onUpdatePane: (instanceId: string, patch: Partial<NewsPaneInstance>) => void;
  onRemovePane: (instanceId: string) => void;
  onOpenAddPane: () => void;
  onResetDesk: () => void;
}

const EMPTY_CTX: CockpitContextValue = {
  t: (k) => k,
  deskTopic: "all",
  panesById: new Map(),
  watchlistSections: [],
  renderPaneBody: () => null,
  onUpdatePane: () => {},
  onRemovePane: () => {},
  onOpenAddPane: () => {},
  onResetDesk: () => {},
};

const CockpitContext = createContext<CockpitContextValue>(EMPTY_CTX);

const FASED_NEWS_DOCK_THEME: DockviewTheme = {
  name: "fased-news",
  className: "dockview-theme-fased-news",
};

const FLUSH_PANE_KINDS = new Set<NewsPaneKind>([
  "heatmap",
  "map",
  "scatter",
  "wire",
]);

function CockpitDockPanel(props: IDockviewPanelProps<{ instanceId?: string }>) {
  const ctx = useContext(CockpitContext);
  const instanceId = props.params?.instanceId || props.api.id;
  const pane = ctx.panesById.get(instanceId);
  if (!pane) {
    return null;
  }
  const flush = FLUSH_PANE_KINDS.has(pane.kind);
  return (
    <div
      className={`nws-cockpit-pane-body ${flush ? "is-flush" : ""}`}
      data-testid={`dock-pane-body-${pane.instanceId}`}
      data-pane-kind={pane.kind}
    >
      {ctx.renderPaneBody(pane)}
    </div>
  );
}

function CockpitTabHeader(
  props: IDockviewPanelHeaderProps<{ instanceId?: string }>,
) {
  const ctx = useContext(CockpitContext);
  const instanceId = props.params?.instanceId || props.api.id;
  const pane = ctx.panesById.get(instanceId);
  const meta = pane ? getPaneCatalogEntry(pane.kind) : null;
  const title = pane
    ? pane.title || ctx.t(meta?.shortLabel ?? pane.kind)
    : props.api.title || instanceId;
  const fullTitle = pane
    ? pane.title || ctx.t(meta?.label ?? pane.kind)
    : title;
  const isPinned = pane?.scopeMode === "pinned";

  const pinParts: string[] = [];
  if (pane && isPinned && meta) {
    if (meta.supportsWatchlistPin && pane.pinnedWatchlistSection) {
      pinParts.push(ctx.t(pane.pinnedWatchlistSection));
    } else if (pane.pinnedTopic) {
      pinParts.push(ctx.t(topicLabelKey(pane.pinnedTopic)));
    }
    if (pane.pinnedRegion) {
      pinParts.push(pane.pinnedRegion.toUpperCase());
    }
    if (pane.pinnedLane === "fast") {
      pinParts.push(ctx.t("Fast"));
    }
  }
  const pinLabel = pinParts.join(" · ");
  const dotTone: PaneDotTone = pane
    ? (ctx.getPaneDotTone?.(pane) ?? (isPinned ? "accent" : "muted"))
    : "muted";
  const canClose = ctx.panesById.size > 1;

  return (
    <div
      className="nws-dock-tab"
      data-testid={`dock-tab-${instanceId}`}
      data-pane-kind={pane?.kind ?? ""}
      title={isPinned && pinLabel ? `${fullTitle} · ${pinLabel}` : fullTitle}
      onClick={() => props.api.setActive()}
    >
      <span className={`nws-dock-tab-dot is-${dotTone}`} aria-hidden="true" />
      <span className="nws-dock-tab-title">{title}</span>
      {isPinned && (
        <span
          className="nws-dock-tab-pin"
          data-testid={`dock-scope-chip-${instanceId}`}
        >
          <Pin size={8} aria-hidden="true" />
          {pinLabel || ctx.t("Pinned")}
        </span>
      )}
      {canClose && (
        <button
          type="button"
          className="nws-dock-tab-close"
          data-testid={`dock-close-${instanceId}`}
          aria-label={ctx.t("Close")}
          title={ctx.t("Close")}
          onPointerDown={(e) => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation();
            props.api.close();
          }}
        >
          <X size={10} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}

function CockpitGroupHeaderActions(props: IDockviewHeaderActionsProps) {
  const ctx = useContext(CockpitContext);
  const [activeId, setActiveId] = useState<string>(
    () => props.activePanel?.id ?? "",
  );
  const [isMaximized, setIsMaximized] = useState<boolean>(() =>
    props.group.api.isMaximized(),
  );
  const [scopeOpen, setScopeOpen] = useState(false);
  const [popPos, setPopPos] = useState<{ top: number; left: number } | null>(
    null,
  );
  const gearBtnRef = useRef<HTMLButtonElement | null>(null);
  const popRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setActiveId(props.activePanel?.id ?? "");
    const d1 = props.group.api.onDidActivePanelChange((ev) => {
      setActiveId(ev.panel?.id ?? "");
      setScopeOpen(false);
    });
    const d2 = props.containerApi.onDidMaximizedGroupChange(() => {
      setIsMaximized(props.group.api.isMaximized());
    });
    return () => {
      d1.dispose();
      d2.dispose();
    };
  }, [props.group, props.containerApi, props.activePanel]);

  useEffect(() => {
    if (!scopeOpen) return;
    function onDocDown(e: MouseEvent) {
      const target = e.target as Node | null;
      if (
        popRef.current?.contains(target) ||
        gearBtnRef.current?.contains(target)
      ) {
        return;
      }
      setScopeOpen(false);
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") setScopeOpen(false);
    }
    window.addEventListener("mousedown", onDocDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDocDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [scopeOpen]);

  const pane = activeId ? ctx.panesById.get(activeId) : undefined;
  const meta = pane ? getPaneCatalogEntry(pane.kind) : null;
  const canConfigureScope = Boolean(
    meta &&
    (meta.supportsTopicPin ||
      meta.supportsRegionPin ||
      meta.supportsLanePin ||
      meta.supportsWatchlistPin),
  );
  const isPinned = pane?.scopeMode === "pinned";
  const controls =
    pane && ctx.renderPaneControls ? ctx.renderPaneControls(pane) : null;

  function toggleScopePopover() {
    if (scopeOpen) {
      setScopeOpen(false);
      return;
    }
    const rect = gearBtnRef.current?.getBoundingClientRect();
    if (rect) {
      const popWidth = 248;
      const left = Math.max(
        8,
        Math.min(window.innerWidth - popWidth - 8, rect.right - popWidth),
      );
      const top = Math.min(window.innerHeight - 240, rect.bottom + 4);
      setPopPos({ top, left });
    }
    setScopeOpen(true);
  }

  function toggleMaximize() {
    if (props.group.api.isMaximized()) {
      props.group.api.exitMaximized();
      setIsMaximized(false);
    } else {
      props.group.api.maximize();
      setIsMaximized(true);
    }
  }

  return (
    <div className="nws-dock-right-acts">
      {controls && <div className="nws-dock-pane-controls">{controls}</div>}
      {pane && (
        <div
          className={`nws-dock-ghost-acts ${scopeOpen || isMaximized ? "is-visible" : ""}`}
        >
          {canConfigureScope && (
            <button
              ref={gearBtnRef}
              type="button"
              className={`nws-dock-ico-btn ${scopeOpen || isPinned ? "is-active" : ""}`}
              data-testid={`dock-settings-btn-${pane.instanceId}`}
              title={ctx.t("Pane settings")}
              aria-label={ctx.t("Pane settings")}
              aria-expanded={scopeOpen}
              onClick={toggleScopePopover}
            >
              <Settings2 size={11} aria-hidden="true" />
            </button>
          )}
          <button
            type="button"
            className={`nws-dock-ico-btn ${isMaximized ? "is-active" : ""}`}
            data-testid={`dock-maximize-btn-${pane.instanceId}`}
            title={isMaximized ? ctx.t("Restore") : ctx.t("Maximize")}
            aria-label={isMaximized ? ctx.t("Restore") : ctx.t("Maximize")}
            onClick={toggleMaximize}
          >
            {isMaximized ? (
              <Minimize2 size={11} aria-hidden="true" />
            ) : (
              <Maximize2 size={11} aria-hidden="true" />
            )}
          </button>
        </div>
      )}

      {scopeOpen &&
        pane &&
        meta &&
        popPos &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={popRef}
            className="nws-dock-scope-pop"
            data-testid={`dock-settings-pop-${pane.instanceId}`}
            style={{ top: popPos.top, left: popPos.left }}
          >
            <div className="nws-dock-scope-head">
              <strong>{pane.title || ctx.t(meta.label)}</strong>
              <button
                type="button"
                className="nws-dock-ico-btn"
                aria-label={ctx.t("Close")}
                onClick={() => setScopeOpen(false)}
              >
                <X size={11} aria-hidden="true" />
              </button>
            </div>

            <div className="nws-bento-pop-sec">
              <span className="nws-bento-pop-lbl">{ctx.t("Scope")}</span>
              <div className="nws-reader-view-seg" role="group">
                <button
                  type="button"
                  data-testid="dock-scope-desk"
                  aria-pressed={!isPinned}
                  className={!isPinned ? "is-active" : ""}
                  onClick={() =>
                    ctx.onUpdatePane(pane.instanceId, { scopeMode: "desk" })
                  }
                >
                  {ctx.t("Follow Desk")}
                </button>
                <button
                  type="button"
                  data-testid="dock-scope-pinned"
                  aria-pressed={isPinned}
                  className={isPinned ? "is-active" : ""}
                  onClick={() =>
                    ctx.onUpdatePane(pane.instanceId, {
                      scopeMode: "pinned",
                      pinnedTopic: pane.pinnedTopic ?? ctx.deskTopic,
                    })
                  }
                >
                  {ctx.t("Pin Filter")}
                </button>
              </div>
            </div>

            {isPinned && meta.supportsTopicPin && (
              <div className="nws-bento-pop-sec">
                <span className="nws-bento-pop-lbl">{ctx.t("Topic")}</span>
                <div className="nws-bento-pop-pills">
                  {NEWS_TOPIC_OPTIONS.map((opt) => (
                    <button
                      key={opt.id}
                      type="button"
                      data-testid={`dock-pin-topic-${opt.id}`}
                      className={`nws-cat-pill ${(pane.pinnedTopic ?? ctx.deskTopic) === opt.id ? "is-active" : ""}`}
                      onClick={() =>
                        ctx.onUpdatePane(pane.instanceId, {
                          scopeMode: "pinned",
                          pinnedTopic: opt.id,
                        })
                      }
                    >
                      {ctx.t(opt.label)}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {isPinned && meta.supportsRegionPin && (
              <div className="nws-bento-pop-sec">
                <span className="nws-bento-pop-lbl">{ctx.t("Region")}</span>
                <div className="nws-bento-pop-pills">
                  <button
                    type="button"
                    className={`nws-cat-pill ${!pane.pinnedRegion ? "is-active" : ""}`}
                    onClick={() =>
                      ctx.onUpdatePane(pane.instanceId, { pinnedRegion: "" })
                    }
                  >
                    {ctx.t("All")}
                  </button>
                  {NEWS_REGIONS.map((reg) => (
                    <button
                      key={reg.id}
                      type="button"
                      className={`nws-cat-pill ${pane.pinnedRegion === reg.id ? "is-active" : ""}`}
                      onClick={() =>
                        ctx.onUpdatePane(pane.instanceId, {
                          pinnedRegion: reg.id,
                        })
                      }
                    >
                      {ctx.t(reg.label)}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {isPinned && meta.supportsLanePin && (
              <div className="nws-bento-pop-sec">
                <span className="nws-bento-pop-lbl">{ctx.t("Lane")}</span>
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
                        (pane.pinnedLane ?? "") === val ? "is-active" : ""
                      }
                      onClick={() =>
                        ctx.onUpdatePane(pane.instanceId, { pinnedLane: val })
                      }
                    >
                      {ctx.t(lbl)}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {isPinned && meta.supportsWatchlistPin && (
              <div className="nws-bento-pop-sec">
                <span className="nws-bento-pop-lbl">{ctx.t("Section")}</span>
                <div className="nws-bento-pop-pills">
                  {ctx.watchlistSections.map((sec) => (
                    <button
                      key={sec}
                      type="button"
                      className={`nws-cat-pill ${(pane.pinnedWatchlistSection ?? "All") === sec ? "is-active" : ""}`}
                      onClick={() =>
                        ctx.onUpdatePane(pane.instanceId, {
                          scopeMode: "pinned",
                          pinnedWatchlistSection: sec,
                        })
                      }
                    >
                      {ctx.t(sec)}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>,
          document.body,
        )}
    </div>
  );
}

function CockpitWatermark(_props: IWatermarkPanelProps) {
  const ctx = useContext(CockpitContext);
  return (
    <div className="nws-dock-watermark" data-testid="news-dock-watermark">
      <span>{ctx.t("Empty desk")}</span>
      <div className="nws-dock-watermark-actions">
        <button
          type="button"
          className="wt-btn-soft nws-cmd-mini-btn"
          onClick={ctx.onOpenAddPane}
        >
          <Plus size={12} aria-hidden="true" />
          <span>{ctx.t("Add Pane")}</span>
        </button>
        <button
          type="button"
          className="wt-btn-soft nws-cmd-mini-btn"
          onClick={ctx.onResetDesk}
        >
          <RotateCcw size={11} aria-hidden="true" />
          <span>{ctx.t("Reset layout")}</span>
        </button>
      </div>
    </div>
  );
}

const COCKPIT_COMPONENTS = {
  cockpit: CockpitDockPanel,
};

function readSavedLayout(
  deskId: string,
  panes: NewsPaneInstance[],
): SerializedDockview | null {
  try {
    const raw = localStorage.getItem(`${COCKPIT_DOCK_LAYOUT_PREFIX}${deskId}`);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as SerializedDockview;
    if (!parsed || typeof parsed !== "object" || !parsed.panels) return null;
    const validIds = new Set(panes.map((p) => p.instanceId));
    const savedIds = Object.keys(parsed.panels);
    if (savedIds.length === 0) return null;
    // Ensure saved layout contains valid panel ids matching current desk panes.
    if (!savedIds.every((id) => validIds.has(id))) return null;
    return parsed;
  } catch {
    return null;
  }
}

function buildCompactLayout(
  api: DockviewApi,
  panes: NewsPaneInstance[],
  t: (k: string) => string,
) {
  // On mobile/compact screens, put Wire first & active so headlines are immediately visible.
  const ordered = [...panes].sort((a, b) => {
    if (a.kind === "wire" && b.kind !== "wire") return -1;
    if (b.kind === "wire" && a.kind !== "wire") return 1;
    return 0;
  });
  let firstId = "";
  for (const pane of ordered) {
    const meta = getPaneCatalogEntry(pane.kind);
    const title = pane.title || t(meta.shortLabel);
    api.addPanel({
      id: pane.instanceId,
      component: "cockpit",
      title,
      params: { instanceId: pane.instanceId },
      ...(firstId
        ? { position: { referencePanel: firstId, direction: "within" } }
        : {}),
    });
    if (!firstId) firstId = pane.instanceId;
  }
  if (firstId) api.getPanel(firstId)?.api.setActive();
}

function buildBlueprintDockLayout(
  api: DockviewApi,
  desk: NewsDeskWorkspace,
  t: (k: string) => string,
  containerW: number,
  containerH: number,
) {
  const tpl = NEWS_DESK_TEMPLATES.find((x) => x.id === desk.templateId);
  const layout: CockpitColumnSpec[] | undefined = tpl?.dockLayout;
  const remaining = [...desk.panes];

  const takeByKind = (kind: NewsPaneKind): NewsPaneInstance | undefined => {
    const idx = remaining.findIndex((p) => p.kind === kind);
    if (idx < 0) return undefined;
    const [picked] = remaining.splice(idx, 1);
    return picked;
  };

  if (!layout || layout.length === 0) {
    buildCompactLayout(api, desk.panes, t);
    return;
  }

  const totalW = Math.max(900, containerW || 1280);
  const totalH = Math.max(480, containerH || 700);

  // Resolve exact panes per column & stack first.
  const resolvedCols: Array<{
    widthRatio: number;
    stacks: Array<{ heightRatio: number; panes: NewsPaneInstance[] }>;
  }> = [];

  for (const col of layout) {
    const resolvedStacks: Array<{
      heightRatio: number;
      panes: NewsPaneInstance[];
    }> = [];
    for (const stack of col.stacks) {
      const picked: NewsPaneInstance[] = [];
      for (const kind of stack.panes) {
        const p = takeByKind(kind);
        if (p) picked.push(p);
      }
      if (picked.length > 0) {
        resolvedStacks.push({ heightRatio: stack.heightRatio, panes: picked });
      }
    }
    if (resolvedStacks.length > 0) {
      resolvedCols.push({
        widthRatio: col.widthRatio,
        stacks: resolvedStacks,
      });
    }
  }

  if (resolvedCols.length === 0) {
    buildCompactLayout(api, desk.panes, t);
    return;
  }

  const colLeadIds: string[] = [];
  const stackLeadIds: string[][] = [];
  const primaryPerStack: string[] = [];

  // Pass 1: Build ALL full-height top-level columns left-to-right FIRST so
  // vertical splits inside one column never span across sibling columns.
  for (let c = 0; c < resolvedCols.length; c++) {
    const leadPane = resolvedCols[c].stacks[0].panes[0];
    const meta = getPaneCatalogEntry(leadPane.kind);
    const title = leadPane.title || t(meta.shortLabel);
    api.addPanel({
      id: leadPane.instanceId,
      component: "cockpit",
      title,
      params: { instanceId: leadPane.instanceId },
      ...(c > 0
        ? {
            position: {
              referencePanel: colLeadIds[c - 1],
              direction: "right",
            },
          }
        : {}),
    });
    colLeadIds.push(leadPane.instanceId);
    stackLeadIds.push([leadPane.instanceId]);
    primaryPerStack.push(leadPane.instanceId);
  }

  // Pass 2: Split each column vertically for stacks 1..N.
  for (let c = 0; c < resolvedCols.length; c++) {
    const col = resolvedCols[c];
    for (let s = 1; s < col.stacks.length; s++) {
      const leadPane = col.stacks[s].panes[0];
      const meta = getPaneCatalogEntry(leadPane.kind);
      const title = leadPane.title || t(meta.shortLabel);
      const prevId = stackLeadIds[c][s - 1];
      api.addPanel({
        id: leadPane.instanceId,
        component: "cockpit",
        title,
        params: { instanceId: leadPane.instanceId },
        position: { referencePanel: prevId, direction: "below" },
      });
      stackLeadIds[c].push(leadPane.instanceId);
      primaryPerStack.push(leadPane.instanceId);
    }
  }

  // Pass 3: Add secondary tabs inside each stack ("within").
  for (let c = 0; c < resolvedCols.length; c++) {
    const col = resolvedCols[c];
    for (let s = 0; s < col.stacks.length; s++) {
      const leadId = stackLeadIds[c][s];
      const panes = col.stacks[s].panes;
      for (let i = 1; i < panes.length; i++) {
        const pane = panes[i];
        const meta = getPaneCatalogEntry(pane.kind);
        api.addPanel({
          id: pane.instanceId,
          component: "cockpit",
          title: pane.title || t(meta.shortLabel),
          params: { instanceId: pane.instanceId },
          position: { referencePanel: leadId, direction: "within" },
        });
      }
    }
  }

  // Attach any extra user-added panes into the last column's top stack.
  const anchor = colLeadIds[colLeadIds.length - 1] ?? primaryPerStack[0];
  for (const extra of remaining) {
    const meta = getPaneCatalogEntry(extra.kind);
    api.addPanel({
      id: extra.instanceId,
      component: "cockpit",
      title: extra.title || t(meta.shortLabel),
      params: { instanceId: extra.instanceId },
      ...(anchor
        ? { position: { referencePanel: anchor, direction: "within" } }
        : {}),
    });
  }

  // Pass 4: Apply proportional column widths & stack heights cleanly.
  for (let c = 0; c < resolvedCols.length; c++) {
    const col = resolvedCols[c];
    const leadGroup = api.getPanel(colLeadIds[c])?.group;
    leadGroup?.api.setSize({ width: Math.round(totalW * col.widthRatio) });
    if (col.stacks.length > 1) {
      for (let s = 0; s < col.stacks.length; s++) {
        const g = api.getPanel(stackLeadIds[c][s])?.group;
        g?.api.setSize({
          height: Math.round(totalH * col.stacks[s].heightRatio),
        });
      }
    }
  }

  // Activate the first panel of every stack so every slot shows its hero view.
  for (const leadId of primaryPerStack) {
    api.getPanel(leadId)?.api.setActive();
  }
}

export interface NewsCockpitDockProps {
  t: (key: string) => string;
  desk: NewsDeskWorkspace;
  watchlistSections: string[];
  resetNonce: number;
  handleRef?: MutableRefObject<NewsCockpitHandle | null>;
  renderPaneBody: (pane: NewsPaneInstance) => ReactNode;
  renderPaneControls?: (pane: NewsPaneInstance) => ReactNode;
  getPaneDotTone?: (pane: NewsPaneInstance) => PaneDotTone;
  onUpdatePane: (instanceId: string, patch: Partial<NewsPaneInstance>) => void;
  onRemovePane: (instanceId: string) => void;
  onOpenAddPane: () => void;
  onResetDesk: () => void;
}

export function NewsCockpitDock({
  t,
  desk,
  watchlistSections,
  resetNonce,
  handleRef,
  renderPaneBody,
  renderPaneControls,
  getPaneDotTone,
  onUpdatePane,
  onRemovePane,
  onOpenAddPane,
  onResetDesk,
}: NewsCockpitDockProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const apiRef = useRef<DockviewApi | null>(null);
  const syncingRef = useRef(false);
  const deskRef = useRef(desk);
  deskRef.current = desk;
  const tRef = useRef(t);
  tRef.current = t;
  const onRemoveRef = useRef(onRemovePane);
  onRemoveRef.current = onRemovePane;

  const lastDeskIdRef = useRef(desk.id);
  const lastResetRef = useRef(resetNonce);

  const panesById = useMemo(
    () => new Map(desk.panes.map((p) => [p.instanceId, p])),
    [desk.panes],
  );

  const ctxValue = useMemo<CockpitContextValue>(
    () => ({
      t,
      deskTopic: desk.topic,
      panesById,
      watchlistSections,
      renderPaneBody,
      renderPaneControls,
      getPaneDotTone,
      onUpdatePane,
      onRemovePane,
      onOpenAddPane,
      onResetDesk,
    }),
    [
      t,
      desk.topic,
      panesById,
      watchlistSections,
      renderPaneBody,
      renderPaneControls,
      getPaneDotTone,
      onUpdatePane,
      onRemovePane,
      onOpenAddPane,
      onResetDesk,
    ],
  );

  function mountDeskLayout(
    api: DockviewApi,
    targetDesk: NewsDeskWorkspace,
    forceFresh: boolean,
  ) {
    syncingRef.current = true;
    try {
      api.clear();
      const isCompact =
        typeof window !== "undefined" ? window.innerWidth < 920 : false;
      const saved =
        !forceFresh && !isCompact
          ? readSavedLayout(targetDesk.id, targetDesk.panes)
          : null;
      if (saved) {
        try {
          api.fromJSON(saved);
          return;
        } catch {
          api.clear();
        }
      }
      if (isCompact) {
        buildCompactLayout(api, targetDesk.panes, tRef.current);
      } else {
        const rect = hostRef.current?.getBoundingClientRect();
        buildBlueprintDockLayout(
          api,
          targetDesk,
          tRef.current,
          rect?.width ?? 1280,
          rect?.height ?? 720,
        );
      }
    } finally {
      syncingRef.current = false;
    }
  }

  // Expose imperative actions for + Add Pane and topic-driven Map/Heatmap tab focus.
  useEffect(() => {
    if (!handleRef) return;
    handleRef.current = {
      addPane(pane: NewsPaneInstance) {
        const api = apiRef.current;
        if (!api) return;
        const existing = api.getPanel(pane.instanceId);
        if (existing) {
          existing.api.setActive();
          return;
        }
        const meta = getPaneCatalogEntry(pane.kind);
        const title = pane.title || tRef.current(meta.shortLabel);
        const refPanel =
          api.activePanel ?? api.panels[api.panels.length - 1] ?? undefined;
        const created = api.addPanel({
          id: pane.instanceId,
          component: "cockpit",
          title,
          params: { instanceId: pane.instanceId },
          ...(refPanel
            ? { position: { referencePanel: refPanel.id, direction: "within" } }
            : {}),
        });
        created.api.setActive();
      },
      focusKind(kind: NewsPaneKind) {
        const api = apiRef.current;
        if (!api) return;
        const match = deskRef.current.panes.find(
          (p) => p.kind === kind && p.scopeMode === "desk",
        );
        if (!match) return;
        api.getPanel(match.instanceId)?.api.setActive();
      },
      removePane(instanceId: string) {
        const api = apiRef.current;
        if (!api) return;
        const p = api.getPanel(instanceId);
        if (p) p.api.close();
      },
    };
    return () => {
      handleRef.current = null;
    };
  }, [handleRef]);

  // Rebuild layout when switching Desk Template or clicking Reset.
  useEffect(() => {
    const api = apiRef.current;
    if (!api) return;
    const deskChanged = desk.id !== lastDeskIdRef.current;
    const resetChanged = resetNonce !== lastResetRef.current;
    if (!deskChanged && !resetChanged) return;
    lastDeskIdRef.current = desk.id;
    lastResetRef.current = resetNonce;
    mountDeskLayout(api, desk, resetChanged);
  }, [desk, resetNonce]);

  // Declaratively mount any newly added pane instances not yet in Dockview.
  useEffect(() => {
    const api = apiRef.current;
    if (!api || syncingRef.current) return;
    if (desk.id !== lastDeskIdRef.current) return;
    for (const pane of desk.panes) {
      if (api.getPanel(pane.instanceId)) continue;
      const meta = getPaneCatalogEntry(pane.kind);
      const title = pane.title || tRef.current(meta.shortLabel);
      const refPanel =
        api.activePanel ?? api.panels[api.panels.length - 1] ?? undefined;
      const created = api.addPanel({
        id: pane.instanceId,
        component: "cockpit",
        title,
        params: { instanceId: pane.instanceId },
        ...(refPanel
          ? { position: { referencePanel: refPanel.id, direction: "within" } }
          : {}),
      });
      created.api.setActive();
    }
  }, [desk.id, desk.panes]);

  // Press Escape to exit any maximized Dockview group cleanly.
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key !== "Escape") return;
      const api = apiRef.current;
      if (!api || !api.hasMaximizedGroup()) return;
      api.exitMaximizedGroup();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  function handleReady(event: DockviewReadyEvent) {
    const api = event.api;
    apiRef.current = api;
    mountDeskLayout(api, deskRef.current, false);

    api.onDidLayoutChange(() => {
      if (syncingRef.current) return;
      if (typeof window !== "undefined" && window.innerWidth < 920) return;
      try {
        localStorage.setItem(
          `${COCKPIT_DOCK_LAYOUT_PREFIX}${deskRef.current.id}`,
          JSON.stringify(api.toJSON()),
        );
      } catch {}
    });

    api.onDidRemovePanel((panel) => {
      if (syncingRef.current) return;
      onRemoveRef.current(panel.id);
    });
  }

  return (
    <CockpitContext.Provider value={ctxValue}>
      <div
        ref={hostRef}
        className="nws-cockpit-host"
        data-testid="news-cockpit-dock"
      >
        <DockviewReact
          theme={FASED_NEWS_DOCK_THEME}
          components={COCKPIT_COMPONENTS}
          defaultTabComponent={CockpitTabHeader}
          rightHeaderActionsComponent={CockpitGroupHeaderActions}
          watermarkComponent={CockpitWatermark}
          onReady={handleReady}
        />
      </div>
    </CockpitContext.Provider>
  );
}

export default NewsCockpitDock;
