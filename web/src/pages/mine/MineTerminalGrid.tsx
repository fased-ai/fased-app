import {
  useEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import {
  BarChart3,
  BookOpen,
  CandlestickChart,
  Coins,
  Layers,
  List,
  Pickaxe,
  Wallet,
  X,
} from "../../icons";
import { TerminalGrid } from "../../components/terminal/TerminalGrid";
import {
  getMineCatalogEntry,
  getMinePaneTabs,
  isPureClassicPanes,
  MINE_PANE_CATALOG,
  MINE_PANE_GROUPS,
  moveMinePane,
  resizeMinePane,
  resolveMineActiveTab,
  type MinePaneInstance,
  type MinePaneKind,
  type MinePaneTab,
} from "./mine-terminal-templates";
import "./MineTerminalGrid.css";

export function MinePaneIcon({
  kind,
  size = 12,
}: {
  kind: MinePaneKind;
  size?: number;
}) {
  switch (kind) {
    case "chart":
      return <CandlestickChart size={size} aria-hidden="true" />;
    case "composer":
      return <Pickaxe size={size} aria-hidden="true" />;
    case "records":
      return <List size={size} aria-hidden="true" />;
    case "depth":
      return <Layers size={size} aria-hidden="true" />;
    case "stake":
      return <Coins size={size} aria-hidden="true" />;
    case "portfolio":
      return <Wallet size={size} aria-hidden="true" />;
    case "assets":
      return <BarChart3 size={size} aria-hidden="true" />;
    case "journal":
      return <BookOpen size={size} aria-hidden="true" />;
  }
}

export interface MineTerminalGridProps {
  t: (key: string) => string;
  panes: MinePaneInstance[];
  activeTemplateId: string;
  mobileView: "mine" | "chart" | "activity";
  chartExpanded?: boolean;
  onChartExpandedChange?: (expanded: boolean) => void;
  renderPaneBody: (pane: MinePaneInstance, activeTab: MinePaneTab) => ReactNode;
  renderPaneControls?: (
    pane: MinePaneInstance,
    activeTab: MinePaneTab,
  ) => ReactNode;
  onCommitPanes: (panes: MinePaneInstance[]) => void;
  onRemovePane: (instanceId: string) => void;
  onAddPaneTab: (instanceId: string, kind: MinePaneKind) => void;
  onSelectPaneTab: (instanceId: string, tabId: string) => void;
  onRemovePaneTab: (instanceId: string, tabId: string) => void;
}

export function MineTerminalGrid({
  t,
  panes,
  activeTemplateId,
  mobileView,
  chartExpanded = false,
  onChartExpandedChange,
  renderPaneBody,
  renderPaneControls,
  onCommitPanes,
  onRemovePane,
  onAddPaneTab,
  onSelectPaneTab,
  onRemovePaneTab,
}: MineTerminalGridProps) {
  const [maximizedId, setMaximizedId] = useState("");
  const [addTabState, setAddTabState] = useState<{
    id: string;
    top: number;
    left: number;
  } | null>(null);
  const addTabPopRef = useRef<HTMLDivElement | null>(null);

  const chartPaneId =
    panes.find((p) => resolveMineActiveTab(p).kind === "chart")?.instanceId ??
    "";
  const externalMaxId = chartExpanded && chartPaneId ? chartPaneId : "";

  useEffect(() => {
    if (addTabState && !panes.some((p) => p.instanceId === addTabState.id)) {
      setAddTabState(null);
    }
  }, [panes, addTabState]);

  useEffect(() => {
    if (!addTabState) return;
    const onDown = (e: MouseEvent) => {
      if (addTabPopRef.current?.contains(e.target as Node)) return;
      setAddTabState(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setAddTabState(null);
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [addTabState]);

  function openAddTabPopover(
    e: ReactMouseEvent<HTMLButtonElement>,
    paneId: string,
  ) {
    e.stopPropagation();
    if (addTabState?.id === paneId) {
      setAddTabState(null);
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    const popW = 304;
    const left = Math.max(
      8,
      Math.min(window.innerWidth - popW - 8, rect.right - popW),
    );
    const top = Math.max(
      8,
      Math.min(window.innerHeight - 320, rect.bottom + 4),
    );
    setAddTabState({ id: paneId, top, left });
  }

  const isMobileClassic =
    activeTemplateId === "classic" && isPureClassicPanes(panes);

  const viewportClass = [
    "mine-tg-viewport",
    isMobileClassic ? `is-mine-classic-mobile mine-mobile-${mobileView}` : "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <TerminalGrid<MinePaneInstance, MinePaneTab>
      panes={panes}
      t={t}
      minRowPx={24}
      seamPx={2}
      mobileStackBreakpoint="768"
      maximizedId={maximizedId}
      onMaximizedIdChange={(nextId) => {
        setMaximizedId(nextId);
        if (!nextId && chartExpanded && onChartExpandedChange) {
          onChartExpandedChange(false);
        }
      }}
      externalMaximizedId={externalMaxId}
      viewportTestId="mine-terminal-grid"
      viewportClassName={viewportClass}
      getTabs={getMinePaneTabs}
      getTabId={(tab) => tab.id}
      getActiveTab={resolveMineActiveTab}
      getTabLabel={(_pane, tab) => t(getMineCatalogEntry(tab.kind).shortLabel)}
      getTabTitle={(_pane, tab) => t(getMineCatalogEntry(tab.kind).label)}
      getHeadTitle={(_pane, activeTab) =>
        t(getMineCatalogEntry(activeTab.kind).label)
      }
      getTileTestId={(pane) => `mine-pane-${pane.instanceId}`}
      getTileDataAttrs={(_pane, activeTab) => ({
        "data-mine-pane-kind": activeTab.kind,
      })}
      getHeadTestId={(pane) => `mine-pane-head-${pane.instanceId}`}
      getTabTestId={(_pane, tab) => `mine-tab-${tab.id}`}
      getTabCloseTestId={(_pane, tab) => `mine-tab-close-${tab.id}`}
      getAddTabTestId={(pane) => `mine-add-tab-${pane.instanceId}`}
      getMaximizeTestId={(pane) => `mine-max-${pane.instanceId}`}
      getCloseTestId={(pane) => `mine-close-${pane.instanceId}`}
      getResizeTestId={(pane) => `mine-resize-${pane.instanceId}`}
      isPaneFlush={(_pane, activeTab) =>
        Boolean(getMineCatalogEntry(activeTab.kind).flush)
      }
      isPaneBodyScroll={(_pane, activeTab) =>
        Boolean(getMineCatalogEntry(activeTab.kind).bodyScroll)
      }
      isPaneMenuOpen={(pane) => addTabState?.id === pane.instanceId}
      canClosePane={(_pane, count) => count > 1}
      getBodyClassName={(_pane, activeTab) => {
        const cls = ["mine-tg-body", `is-kind-${activeTab.kind}`];
        if (
          activeTab.kind === "stake" ||
          activeTab.kind === "portfolio" ||
          activeTab.kind === "assets"
        ) {
          cls.push("mine-tg-embedded-subpage");
        }
        return cls.join(" ");
      }}
      renderPaneControls={renderPaneControls}
      renderBody={(pane, activeTab) => renderPaneBody(pane, activeTab)}
      onCommitPanes={onCommitPanes}
      onMovePane={moveMinePane}
      onResizePane={resizeMinePane}
      onSelectTab={(pane, tabId) => onSelectPaneTab(pane.instanceId, tabId)}
      onRemoveTab={(pane, tab) => onRemovePaneTab(pane.instanceId, tab.id)}
      onOpenAddTab={(e, pane) => openAddTabPopover(e, pane.instanceId)}
      onRemovePane={(pane) => {
        if (maximizedId === pane.instanceId) setMaximizedId("");
        onRemovePane(pane.instanceId);
      }}
      renderOverlays={() =>
        addTabState &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={addTabPopRef}
            className="mine-tg-addtab-pop"
            data-testid={`mine-addtab-pop-${addTabState.id}`}
            style={{ top: addTabState.top, left: addTabState.left }}
          >
            <div className="mine-tg-pop-head">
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
            <div className="mine-tg-addpane-groups">
              {MINE_PANE_GROUPS.map((grp) => (
                <div key={grp.id} className="mine-tg-addpane-grp">
                  <span className="mine-tg-addpane-lbl">{t(grp.label)}</span>
                  <div className="mine-tg-addpane-grid">
                    {MINE_PANE_CATALOG.filter((e) => e.group === grp.id).map(
                      (entry) => (
                        <button
                          key={entry.kind}
                          type="button"
                          className="mine-tg-addpane-item"
                          data-testid={`mine-addtab-kind-${entry.kind}`}
                          onClick={() => {
                            onAddPaneTab(addTabState.id, entry.kind);
                            setAddTabState(null);
                          }}
                        >
                          <MinePaneIcon kind={entry.kind} size={12} />
                          <span>{t(entry.label)}</span>
                        </button>
                      ),
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>,
          document.body,
        )
      }
    />
  );
}
