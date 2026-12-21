import { useWorkspaceLayout } from "../../use-workspace-layout";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  addOverviewPane,
  addOverviewPaneTab,
  buildOverviewTemplatePanes,
  isOverviewMineBridgeKind,
  isOverviewTradeBridgeKind,
  loadOverviewWorkspaceState,
  OVERVIEW_STORAGE_KEY,
  OVERVIEW_TEMPLATES,
  overviewHasAnyKind,
  removeOverviewPane,
  removeOverviewPaneTab,
  saveOverviewWorkspaceState,
  selectOverviewPaneTab,
  toTradeNewsBridgeKind,
  type OverviewCustomTemplate,
  type OverviewPaneInstance,
  type OverviewPaneKind,
} from "../../components/overview/overview-templates";
import { type Instrument } from "../../market-data";
export function useOverviewLayout() {
  // Composable terminal state (persisted in localStorage)
  const [wsState, updateWorkspaceState] = useWorkspaceLayout(
    OVERVIEW_STORAGE_KEY,
    loadOverviewWorkspaceState,
    saveOverviewWorkspaceState,
  );
  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [addPaneOpen, setAddPaneOpen] = useState(false);
  const templatesMenuRef = useRef<HTMLDivElement | null>(null);
  const addPaneMenuRef = useRef<HTMLDivElement | null>(null);

  // Cross-pane bridged instruments & active symbol sync (lazy-hydrated only when needed)
  const [hlInstruments, setHlInstruments] = useState<Instrument[]>([]);
  const [bridgeSymbolReq, setBridgeSymbolReq] = useState<{
    venue?: string;
    symbol: string;
    nonce: number;
  } | null>(null);

  const activeTemplate = useMemo(
    () =>
      OVERVIEW_TEMPLATES.find((tpl) => tpl.id === wsState.activeTemplateId) ??
      OVERVIEW_TEMPLATES[0],
    [wsState.activeTemplateId],
  );

  const activePanes = useMemo<OverviewPaneInstance[]>(
    () =>
      wsState.panesByTemplate[wsState.activeTemplateId] ??
      buildOverviewTemplatePanes(wsState.activeTemplateId),
    [wsState.panesByTemplate, wsState.activeTemplateId],
  );

  const hasMineBridgePanes = useMemo(
    () => overviewHasAnyKind(activePanes, isOverviewMineBridgeKind),
    [activePanes],
  );

  const hasTradeBridgePanes = useMemo(
    () => overviewHasAnyKind(activePanes, isOverviewTradeBridgeKind),
    [activePanes],
  );

  const hasNewsBridgePanes = useMemo(
    () =>
      overviewHasAnyKind(
        activePanes,
        (kind) => toTradeNewsBridgeKind(kind) !== null,
      ),
    [activePanes],
  );

  const commitActivePanes = useCallback(
    (nextPanes: OverviewPaneInstance[]) => {
      updateWorkspaceState((prev) => ({
        ...prev,
        panesByTemplate: {
          ...prev.panesByTemplate,
          [prev.activeTemplateId]: nextPanes,
        },
      }));
    },
    [updateWorkspaceState],
  );

  const handleSelectBuiltInTemplate = useCallback(
    (templateId: string) => {
      updateWorkspaceState((prev) => ({
        ...prev,
        activeTemplateId: templateId,
        panesByTemplate: prev.panesByTemplate[templateId]
          ? prev.panesByTemplate
          : {
              ...prev.panesByTemplate,
              [templateId]: buildOverviewTemplatePanes(templateId),
            },
      }));
      setTemplatesOpen(false);
    },
    [updateWorkspaceState],
  );

  const handleResetLayout = useCallback(() => {
    updateWorkspaceState((prev) => ({
      ...prev,
      panesByTemplate: {
        ...prev.panesByTemplate,
        [prev.activeTemplateId]: buildOverviewTemplatePanes(
          prev.activeTemplateId,
        ),
      },
    }));
    setTemplatesOpen(false);
  }, [updateWorkspaceState]);

  const handleSaveCustomTemplate = useCallback(
    (name: string) => {
      const clean = name.trim().slice(0, 48);
      if (!clean) return;
      const entry: OverviewCustomTemplate = {
        id: `ov-custom-${Date.now().toString(36)}`,
        name: clean,
        createdAt: Date.now(),
        panes: activePanes.map((p) => ({
          ...p,
          ...(p.tabs ? { tabs: p.tabs.map((tb) => ({ ...tb })) } : {}),
        })),
      };
      updateWorkspaceState((prev) => ({
        ...prev,
        customTemplates: [entry, ...prev.customTemplates].slice(0, 16),
      }));
    },
    [activePanes, updateWorkspaceState],
  );

  const handleApplyCustomTemplate = useCallback(
    (customId: string) => {
      updateWorkspaceState((prev) => {
        const found = prev.customTemplates.find((c) => c.id === customId);
        if (!found) return prev;
        return {
          ...prev,
          activeTemplateId: "custom",
          panesByTemplate: {
            ...prev.panesByTemplate,
            custom: found.panes.map((p) => ({
              ...p,
              ...(p.tabs ? { tabs: p.tabs.map((tb) => ({ ...tb })) } : {}),
            })),
          },
        };
      });
      setTemplatesOpen(false);
    },
    [updateWorkspaceState],
  );

  const handleDeleteCustomTemplate = useCallback(
    (customId: string) => {
      updateWorkspaceState((prev) => ({
        ...prev,
        customTemplates: prev.customTemplates.filter((c) => c.id !== customId),
      }));
    },
    [updateWorkspaceState],
  );

  const handleAddPane = useCallback(
    (kind: OverviewPaneKind) => {
      commitActivePanes(addOverviewPane(activePanes, kind));
      setAddPaneOpen(false);
    },
    [activePanes, commitActivePanes],
  );

  const handleRemovePane = useCallback(
    (instanceId: string) => {
      commitActivePanes(removeOverviewPane(activePanes, instanceId));
    },
    [activePanes, commitActivePanes],
  );

  const handleAddPaneTab = useCallback(
    (instanceId: string, kind: OverviewPaneKind) => {
      commitActivePanes(addOverviewPaneTab(activePanes, instanceId, kind));
    },
    [activePanes, commitActivePanes],
  );

  const handleSelectPaneTab = useCallback(
    (instanceId: string, tabId: string) => {
      commitActivePanes(selectOverviewPaneTab(activePanes, instanceId, tabId));
    },
    [activePanes, commitActivePanes],
  );

  const handleRemovePaneTab = useCallback(
    (instanceId: string, tabId: string) => {
      commitActivePanes(removeOverviewPaneTab(activePanes, instanceId, tabId));
    },
    [activePanes, commitActivePanes],
  );

  // Close top-bar popovers on outside click / Escape
  useEffect(() => {
    if (!templatesOpen && !addPaneOpen) return;
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (templatesMenuRef.current?.contains(target)) return;
      if (addPaneMenuRef.current?.contains(target)) return;
      setTemplatesOpen(false);
      setAddPaneOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setTemplatesOpen(false);
        setAddPaneOpen(false);
      }
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [templatesOpen, addPaneOpen]);

  return {
    wsState,
    templatesOpen,
    setTemplatesOpen,
    addPaneOpen,
    setAddPaneOpen,
    templatesMenuRef,
    addPaneMenuRef,
    hlInstruments,
    setHlInstruments,
    bridgeSymbolReq,
    setBridgeSymbolReq,
    activeTemplate,
    activePanes,
    hasMineBridgePanes,
    hasTradeBridgePanes,
    hasNewsBridgePanes,
    commitActivePanes,
    handleSelectBuiltInTemplate,
    handleResetLayout,
    handleSaveCustomTemplate,
    handleApplyCustomTemplate,
    handleDeleteCustomTemplate,
    handleAddPane,
    handleRemovePane,
    handleAddPaneTab,
    handleSelectPaneTab,
    handleRemovePaneTab,
  };
}
export type OverviewLayout = ReturnType<typeof useOverviewLayout>;
