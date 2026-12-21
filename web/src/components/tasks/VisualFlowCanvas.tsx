import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  Bell,
  Bot,
  Check,
  Database,
  Grid2x2,
  Play,
  Plus,
  Radio,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  X,
  Zap,
} from "../../icons";
import {
  autoLayoutWorkflowGraph,
  computeBezierPath,
  hasCycleInWorkflowGraph,
  NODE_PALETTE_TEMPLATES,
  nodeKindLabel,
  parseNodeTraces,
  taskEdgeConditionLabel,
  type EdgeCondition,
  type NodeTrace,
  type TaskRun,
  type UniversalTask,
  type WorkflowEdge,
  type WorkflowGraph,
  type WorkflowNode,
  type WorkflowNodeKind,
} from "../../tasks";
import { useUI } from "../../ui-preferences";
import "../../pages/TasksWorkspace.css";

const NODE_WIDTH = 200;
const NODE_HEIGHT = 82;
const GRID_STEP = 20;

function snapGrid(value: number): number {
  return Math.max(20, Math.round(value / GRID_STEP) * GRID_STEP);
}

function buildStarterGraph(task: UniversalTask): WorkflowGraph {
  const nodes: WorkflowNode[] = [
    {
      id: "trigger",
      kind: "trigger",
      subtype: task.scheduleKind || "interval",
      label: "Schedule Trigger",
      x: 40,
      y: 60,
    },
    {
      id: "data",
      kind: "data",
      subtype:
        task.goalDomain === "mining"
          ? "wen_round"
          : task.goalDomain === "news"
            ? "world_intel"
            : "market_candle",
      label:
        task.goalDomain === "mining"
          ? "WEN Round Feed"
          : task.goalDomain === "news"
            ? "WorldIntel Feed"
            : "Market Candles",
      x: 280,
      y: 60,
      config: {
        venue: task.executionBinding?.venue || "",
        symbol: task.executionBinding?.symbol || "",
      },
    },
    {
      id: "condition",
      kind: "condition",
      subtype: "threshold",
      label: "Signal Filter",
      x: 520,
      y: 60,
      config: { minUrgency: 0.7 },
    },
  ];
  const edges: WorkflowEdge[] = [
    {
      id: "e-trigger-data",
      source: "trigger",
      target: "data",
      condition: "always",
    },
    {
      id: "e-data-condition",
      source: "data",
      target: "condition",
      condition: "on_success",
    },
  ];
  let prevId = "condition";
  if (task.execMode !== "standalone") {
    nodes.push({
      id: "governor",
      kind: "ai_governor",
      subtype: "llm_eval",
      label: "AI Governor",
      x: 760,
      y: 60,
    });
    edges.push({
      id: "e-cond-gov",
      source: prevId,
      target: "governor",
      condition: "on_signal",
    });
    prevId = "governor";
  }
  nodes.push({
    id: "action",
    kind: "action",
    subtype: task.goalDomain === "mining" ? "wen_mine" : "trade_order",
    label: task.goalDomain === "mining" ? "WEN Mining" : "Execute Action",
    x: prevId === "governor" ? 1000 : 760,
    y: 60,
  });
  edges.push({
    id: "e-prev-action",
    source: prevId,
    target: "action",
    condition: "on_signal",
  });
  nodes.push({
    id: "reflect",
    kind: "reflect",
    subtype: "reflect_4gate",
    label: "Self-Learn & Validate",
    x: prevId === "governor" ? 1240 : 1000,
    y: 60,
  });
  edges.push({
    id: "e-action-reflect",
    source: "action",
    target: "reflect",
    condition: "on_success",
  });
  return autoLayoutWorkflowGraph({
    version: 1,
    nodes,
    edges,
    viewport: { x: 0, y: 0, zoom: 1 },
  });
}

function resolveInitialGraph(task: UniversalTask): WorkflowGraph {
  if (task.workflowGraph && task.workflowGraph.nodes.length > 0) {
    return {
      version: task.workflowGraph.version || 1,
      nodes: task.workflowGraph.nodes.map((n) => ({
        ...n,
        config: n.config ? { ...n.config } : undefined,
      })),
      edges: task.workflowGraph.edges.map((e) => ({
        ...e,
        payloadMap: e.payloadMap ? { ...e.payloadMap } : undefined,
      })),
      viewport: {
        x: task.workflowGraph.viewport?.x ?? 0,
        y: task.workflowGraph.viewport?.y ?? 0,
        zoom: task.workflowGraph.viewport?.zoom || 1,
      },
    };
  }
  return buildStarterGraph(task);
}

function NodeKindIcon({ kind }: { kind: WorkflowNodeKind }) {
  switch (kind) {
    case "trigger":
      return <Radio size={13} aria-hidden="true" />;
    case "data":
      return <Database size={13} aria-hidden="true" />;
    case "condition":
      return <SlidersHorizontal size={13} aria-hidden="true" />;
    case "ai_governor":
      return <Bot size={13} aria-hidden="true" />;
    case "action":
      return <Play size={13} aria-hidden="true" />;
    case "notify":
      return <Bell size={13} aria-hidden="true" />;
    case "reflect":
      return <Sparkles size={13} aria-hidden="true" />;
  }
}

function traceTone(status?: string): "is-ok" | "is-warn" | "is-danger" | "" {
  if (status === "completed") return "is-ok";
  if (status === "failed") return "is-danger";
  if (status === "skipped") return "is-warn";
  return "";
}

type DragState = {
  nodeId: string;
  startClientX: number;
  startClientY: number;
  originX: number;
  originY: number;
};

type WireDraft = {
  sourceId: string;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
};

export function VisualFlowCanvas({
  task,
  latestRun,
  busy = false,
  onSaveGraph,
  onRunNow,
}: {
  task: UniversalTask;
  latestRun?: TaskRun | null;
  busy?: boolean;
  onSaveGraph: (
    taskId: string,
    graph: WorkflowGraph,
    policyHash: string,
  ) => Promise<void>;
  onRunNow: (task: UniversalTask) => Promise<void> | void;
}) {
  const { t } = useUI();
  const stageRef = useRef<HTMLDivElement | null>(null);

  const [graph, setGraph] = useState<WorkflowGraph>(() =>
    resolveInitialGraph(task),
  );
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [savedPulse, setSavedPulse] = useState(false);
  const [canvasNotice, setCanvasNotice] = useState("");
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [selectedNodeId, setSelectedNodeId] = useState("");
  const [selectedEdgeId, setSelectedEdgeId] = useState("");
  const [connectTargetId, setConnectTargetId] = useState("");
  const [dragState, setDragState] = useState<DragState | null>(null);
  const [wireDraft, setWireDraft] = useState<WireDraft | null>(null);

  const taskSyncKey = `${task.id}:${task.updatedAt}:${task.workflowGraph?.nodes?.length ?? 0}`;
  const lastTaskIdRef = useRef(task.id);

  const basePolicy = useRef(task.policyHash);
  useEffect(() => {
    const taskChanged = lastTaskIdRef.current !== task.id;
    lastTaskIdRef.current = task.id;
    if (taskChanged || !dirty) {
      basePolicy.current = task.policyHash;
      setGraph(resolveInitialGraph(task));
      setDirty(false);
      setCanvasNotice("");
      if (taskChanged) {
        setSelectedNodeId("");
        setSelectedEdgeId("");
        setPaletteOpen(false);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [taskSyncKey]);

  const traceMap = useMemo(() => {
    const map = new Map<string, NodeTrace>();
    for (const tr of parseNodeTraces(latestRun?.resultJson)) {
      map.set(tr.nodeId, tr);
    }
    return map;
  }, [latestRun?.resultJson]);

  const nodeMap = useMemo(
    () => new Map(graph.nodes.map((n) => [n.id, n])),
    [graph.nodes],
  );

  const paletteGroups = useMemo(() => {
    const groups = new Map<string, (typeof NODE_PALETTE_TEMPLATES)[number][]>();
    for (const item of NODE_PALETTE_TEMPLATES) {
      const list = groups.get(item.category) ?? [];
      list.push(item);
      groups.set(item.category, list);
    }
    return [...groups.entries()];
  }, []);

  const zoom = Math.min(1.4, Math.max(0.6, graph.viewport?.zoom || 1));

  const stageBounds = useMemo(() => {
    let maxX = 820;
    let maxY = 260;
    for (const n of graph.nodes) {
      maxX = Math.max(maxX, n.x + NODE_WIDTH + 80);
      maxY = Math.max(maxY, n.y + NODE_HEIGHT + 80);
    }
    return { width: maxX, height: maxY };
  }, [graph.nodes]);

  const selectedNode = selectedNodeId
    ? (nodeMap.get(selectedNodeId) ?? null)
    : null;
  const selectedEdge = selectedEdgeId
    ? (graph.edges.find((e) => e.id === selectedEdgeId) ?? null)
    : null;

  function mutateGraph(updater: (prev: WorkflowGraph) => WorkflowGraph) {
    setGraph((prev) => updater(prev));
    setDirty(true);
    setSavedPulse(false);
    setCanvasNotice("");
  }

  function addNodeFromPalette(tpl: (typeof NODE_PALETTE_TEMPLATES)[number]) {
    const uniqueSuffix = `${Date.now().toString(36).slice(-4)}-${graph.nodes.length + 1}`;
    const newId = `${tpl.kind}-${uniqueSuffix}`;
    const anchor =
      (selectedNodeId ? nodeMap.get(selectedNodeId) : undefined) ??
      graph.nodes[graph.nodes.length - 1];
    const x = anchor ? snapGrid(anchor.x + 320) : 40;
    const y = anchor ? snapGrid(anchor.y) : 60;
    const newNode: WorkflowNode = {
      id: newId,
      kind: tpl.kind,
      subtype: tpl.subtype,
      label: tpl.label,
      x,
      y,
      config:
        tpl.kind === "data" && tpl.subtype === "market_candle"
          ? {
              venue: task.executionBinding?.venue || "hyperliquid",
              symbol: task.executionBinding?.symbol || "BTC",
            }
          : tpl.kind === "condition" && tpl.subtype === "dip_filter"
            ? { dipPct: 2.0 }
            : tpl.kind === "condition" && tpl.subtype === "fasedscript"
              ? { scriptId: task.attachments?.scriptId || "ema-rsi-trend" }
              : tpl.kind === "condition"
                ? { minUrgency: 0.7 }
                : tpl.kind === "action" && tpl.subtype === "trade_order"
                  ? { side: "buy", notionalUsd: 250, orderType: "market" }
                  : tpl.kind === "ai_governor"
                    ? {
                        provider:
                          tpl.subtype === "grok_sentiment" ? "xai" : "auto",
                        model: tpl.subtype === "grok_sentiment" ? "grok-3" : "",
                        prompt: "Evaluate market regime, orderflow, and risk.",
                      }
                    : tpl.kind === "action" && tpl.subtype === "grid_ladder"
                      ? {
                          lowerPrice: 0,
                          upperPrice: 0,
                          levels: 6,
                          totalUsd: 1000,
                          side: "neutral",
                        }
                      : tpl.kind === "action" && tpl.subtype === "dca_buy"
                        ? { amountUsd: 100, dipPct: 2.0, maxOrders: 5 }
                        : tpl.kind === "action" && tpl.subtype === "twap_order"
                          ? {
                              side: "buy",
                              totalUsd: 500,
                              slices: 6,
                              durationMin: 30,
                            }
                          : undefined,
    };

    mutateGraph((prev) => {
      const nextNodes = [...prev.nodes, newNode];
      const nextEdges = [...prev.edges];
      if (anchor) {
        const candidate: WorkflowEdge = {
          id: `e-${anchor.id}-${newId}`,
          source: anchor.id,
          target: newId,
          condition: tpl.kind === "action" ? "on_signal" : "on_success",
        };
        if (!hasCycleInWorkflowGraph(nextNodes, [...nextEdges, candidate])) {
          nextEdges.push(candidate);
        }
      }
      return { ...prev, nodes: nextNodes, edges: nextEdges };
    });

    setSelectedNodeId(newId);
    setSelectedEdgeId("");
    setPaletteOpen(false);
  }

  function tryAddEdge(sourceId: string, targetId: string) {
    if (!sourceId || !targetId || sourceId === targetId) return;
    if (
      graph.edges.some((e) => e.source === sourceId && e.target === targetId)
    ) {
      return;
    }
    const edge: WorkflowEdge = {
      id: `e-${sourceId}-${targetId}-${Date.now().toString(36).slice(-3)}`,
      source: sourceId,
      target: targetId,
      condition: "on_signal",
    };
    if (hasCycleInWorkflowGraph(graph.nodes, [...graph.edges, edge])) {
      setCanvasNotice(t("Cycles are not allowed in workflow graphs."));
      return;
    }
    mutateGraph((prev) => ({ ...prev, edges: [...prev.edges, edge] }));
    setSelectedEdgeId(edge.id);
    setSelectedNodeId("");
  }

  function handleAutoLayout() {
    mutateGraph((prev) => autoLayoutWorkflowGraph(prev));
  }

  function adjustZoom(delta: number) {
    setGraph((prev) => ({
      ...prev,
      viewport: {
        ...prev.viewport,
        zoom: Number(
          Math.min(
            1.4,
            Math.max(0.6, (prev.viewport?.zoom || 1) + delta),
          ).toFixed(2),
        ),
      },
    }));
  }

  async function handleSave(): Promise<boolean> {
    if (hasCycleInWorkflowGraph(graph.nodes, graph.edges)) {
      setCanvasNotice(t("Cycles are not allowed in workflow graphs."));
      return false;
    }
    setSaving(true);
    setCanvasNotice("");
    try {
      await onSaveGraph(task.id, graph, basePolicy.current);
      setDirty(false);
      setSavedPulse(true);
      return true;
    } catch (err) {
      setCanvasNotice(
        err instanceof Error ? err.message : t("Failed to save workflow graph"),
      );
      return false;
    } finally {
      setSaving(false);
    }
  }

  async function handleRunFlow() {
    if (dirty) {
      const ok = await handleSave();
      if (!ok) return;
      setCanvasNotice(t("Saved. Review the new revision before running."));
      return;
    }
    await onRunNow(task);
  }

  function toStagePoint(
    clientX: number,
    clientY: number,
  ): { x: number; y: number } {
    const rect = stageRef.current?.getBoundingClientRect();
    if (!rect) return { x: 0, y: 0 };
    return {
      x: (clientX - rect.left) / zoom,
      y: (clientY - rect.top) / zoom,
    };
  }

  function onNodePointerDown(
    e: ReactPointerEvent<HTMLDivElement>,
    node: WorkflowNode,
  ) {
    if ((e.target as HTMLElement).closest("[data-port]")) return;
    e.stopPropagation();
    e.currentTarget.setPointerCapture(e.pointerId);
    setSelectedNodeId(node.id);
    setSelectedEdgeId("");
    setConnectTargetId("");
    setDragState({
      nodeId: node.id,
      startClientX: e.clientX,
      startClientY: e.clientY,
      originX: node.x,
      originY: node.y,
    });
  }

  function onNodePointerMove(e: ReactPointerEvent<HTMLDivElement>) {
    if (!dragState) return;
    const dx = (e.clientX - dragState.startClientX) / zoom;
    const dy = (e.clientY - dragState.startClientY) / zoom;
    const nextX = snapGrid(dragState.originX + dx);
    const nextY = snapGrid(dragState.originY + dy);
    setGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.map((n) =>
        n.id === dragState.nodeId ? { ...n, x: nextX, y: nextY } : n,
      ),
    }));
    setDirty(true);
    setSavedPulse(false);
  }

  function onNodePointerUp(e: ReactPointerEvent<HTMLDivElement>) {
    if (!dragState) return;
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
    setDragState(null);
  }

  function onOutputPortPointerDown(
    e: ReactPointerEvent<HTMLButtonElement>,
    node: WorkflowNode,
  ) {
    e.stopPropagation();
    const x1 = node.x + NODE_WIDTH;
    const y1 = node.y + NODE_HEIGHT / 2;
    setWireDraft({ sourceId: node.id, x1, y1, x2: x1 + 24, y2: y1 });
    setSelectedNodeId(node.id);
    setSelectedEdgeId("");
  }

  function onStagePointerMove(e: ReactPointerEvent<HTMLDivElement>) {
    if (!wireDraft) return;
    const pt = toStagePoint(e.clientX, e.clientY);
    setWireDraft((prev) => (prev ? { ...prev, x2: pt.x, y2: pt.y } : null));
  }

  function onStagePointerUp(e: ReactPointerEvent<HTMLDivElement>) {
    if (!wireDraft) return;
    const hit = document
      .elementFromPoint(e.clientX, e.clientY)
      ?.closest<HTMLElement>("[data-node-id]");
    const targetId = hit?.dataset.nodeId;
    if (targetId && targetId !== wireDraft.sourceId) {
      tryAddEdge(wireDraft.sourceId, targetId);
    }
    setWireDraft(null);
  }

  function updateSelectedNode(patch: Partial<WorkflowNode>) {
    if (!selectedNode) return;
    mutateGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.map((n) =>
        n.id === selectedNode.id ? { ...n, ...patch } : n,
      ),
    }));
  }

  function updateSelectedNodeConfig(key: string, value: unknown) {
    if (!selectedNode) return;
    mutateGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.map((n) =>
        n.id === selectedNode.id
          ? { ...n, config: { ...(n.config ?? {}), [key]: value } }
          : n,
      ),
    }));
  }

  function removeSelectedNode() {
    if (!selectedNode) return;
    const id = selectedNode.id;
    mutateGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.filter((n) => n.id !== id),
      edges: prev.edges.filter((e) => e.source !== id && e.target !== id),
    }));
    setSelectedNodeId("");
  }

  function updateSelectedEdge(patch: Partial<WorkflowEdge>) {
    if (!selectedEdge) return;
    mutateGraph((prev) => ({
      ...prev,
      edges: prev.edges.map((e) =>
        e.id === selectedEdge.id ? { ...e, ...patch } : e,
      ),
    }));
  }

  function updateSelectedEdgeCondition(condition: EdgeCondition) {
    updateSelectedEdge({ condition });
  }

  function removeSelectedEdge() {
    if (!selectedEdge) return;
    const id = selectedEdge.id;
    mutateGraph((prev) => ({
      ...prev,
      edges: prev.edges.filter((e) => e.id !== id),
    }));
    setSelectedEdgeId("");
  }

  const connectableTargets = selectedNode
    ? graph.nodes.filter(
        (n) =>
          n.id !== selectedNode.id &&
          !graph.edges.some(
            (e) => e.source === selectedNode.id && e.target === n.id,
          ),
      )
    : [];

  return (
    <div
      className="tsk-canvas-wrap"
      data-testid="visual-flow-canvas"
      aria-label={t("Visual Flow Canvas")}
    >
      <div className="tsk-canvas-toolbar">
        <div className="tsk-canvas-title-group">
          <strong className="tsk-canvas-task-name">{task.name}</strong>
          <span className="tsk-canvas-count f-mono">
            {graph.nodes.length} {t("nodes")} · {graph.edges.length}{" "}
            {t("wires")}
          </span>
          {dirty && <span className="f-pill is-warn">{t("Unsaved")}</span>}
          {!dirty && savedPulse && (
            <span className="f-pill is-ok">
              <Check size={11} aria-hidden="true" /> {t("Saved")}
            </span>
          )}
        </div>

        <div className="tsk-canvas-controls">
          <div className="tsk-palette-anchor">
            <button
              type="button"
              className="wt-btn-soft"
              aria-expanded={paletteOpen}
              onClick={() => setPaletteOpen((open) => !open)}
            >
              <Plus size={13} aria-hidden="true" />
              <span>{t("Add Node")}</span>
            </button>

            {paletteOpen && (
              <div
                className="tsk-palette-menu"
                role="menu"
                aria-label={t("Node palette")}
              >
                {paletteGroups.map(([category, items]) => (
                  <div key={category} className="tsk-palette-group">
                    <div className="tsk-palette-cat">{t(category)}</div>
                    <div className="tsk-palette-items">
                      {items.map((item) => (
                        <button
                          key={`${item.kind}:${item.subtype}`}
                          type="button"
                          role="menuitem"
                          className="tsk-palette-item"
                          onClick={() => addNodeFromPalette(item)}
                        >
                          <NodeKindIcon kind={item.kind} />
                          <span>{t(item.label)}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>

          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Auto-layout")}
            title={t("Auto-layout")}
            onClick={handleAutoLayout}
          >
            <Grid2x2 size={14} aria-hidden="true" />
          </button>

          <div className="tsk-zoom-group" role="group" aria-label={t("Zoom")}>
            <button
              type="button"
              className="tsk-zoom-btn"
              aria-label={t("Zoom out")}
              onClick={() => adjustZoom(-0.1)}
            >
              −
            </button>
            <span className="tsk-zoom-val f-mono">
              {Math.round(zoom * 100)}%
            </span>
            <button
              type="button"
              className="tsk-zoom-btn"
              aria-label={t("Zoom in")}
              onClick={() => adjustZoom(0.1)}
            >
              +
            </button>
          </div>

          <button
            type="button"
            className={dirty ? "wt-btn-rose-sm" : "wt-btn-soft"}
            disabled={saving || busy}
            onClick={() => void handleSave()}
          >
            <span>{saving ? t("Saving...") : t("Save Graph")}</span>
          </button>

          <button
            type="button"
            className="wt-btn-soft"
            disabled={saving || busy || task.status === "killed"}
            onClick={() => void handleRunFlow()}
          >
            <Zap size={13} aria-hidden="true" />
            <span>{t("Run Flow")}</span>
          </button>
        </div>
      </div>

      {canvasNotice && (
        <div className="tsk-error" role="alert">
          {canvasNotice}
        </div>
      )}

      <div
        className="tsk-canvas-viewport"
        onClick={() => {
          setSelectedNodeId("");
          setSelectedEdgeId("");
          setPaletteOpen(false);
        }}
        onPointerMove={onStagePointerMove}
        onPointerUp={onStagePointerUp}
      >
        <div
          ref={stageRef}
          className="tsk-canvas-stage"
          style={{
            width: stageBounds.width,
            height: stageBounds.height,
            transform: `scale(${zoom})`,
          }}
        >
          <svg
            className="tsk-canvas-svg"
            width={stageBounds.width}
            height={stageBounds.height}
            aria-hidden="true"
          >
            {graph.edges.map((edge) => {
              const src = nodeMap.get(edge.source);
              const dst = nodeMap.get(edge.target);
              if (!src || !dst) return null;
              const x1 = src.x + NODE_WIDTH;
              const y1 = src.y + NODE_HEIGHT / 2;
              const x2 = dst.x;
              const y2 = dst.y + NODE_HEIGHT / 2;
              const d = computeBezierPath(x1, y1, x2, y2);
              const srcTrace = traceMap.get(src.id);
              const active = srcTrace?.status === "completed";
              const selected = edge.id === selectedEdgeId;
              return (
                <path
                  key={edge.id}
                  d={d}
                  className={`tsk-wire-path ${active ? "is-active" : ""} ${selected ? "is-selected" : ""}`}
                />
              );
            })}
            {wireDraft && (
              <path
                d={computeBezierPath(
                  wireDraft.x1,
                  wireDraft.y1,
                  wireDraft.x2,
                  wireDraft.y2,
                )}
                className="tsk-wire-path is-draft"
              />
            )}
          </svg>

          {graph.edges.map((edge) => {
            const src = nodeMap.get(edge.source);
            const dst = nodeMap.get(edge.target);
            if (!src || !dst) return null;
            const mx = (src.x + NODE_WIDTH + dst.x) / 2;
            const my = (src.y + dst.y + NODE_HEIGHT) / 2;
            const selected = edge.id === selectedEdgeId;
            return (
              <button
                key={`pill-${edge.id}`}
                type="button"
                className={`tsk-wire-pill ${selected ? "is-selected" : ""}`}
                style={{ left: mx, top: my }}
                onClick={(e) => {
                  e.stopPropagation();
                  setSelectedEdgeId(edge.id);
                  setSelectedNodeId("");
                }}
              >
                {edge.sourcePort === "true"
                  ? `${t("True")} · `
                  : edge.sourcePort === "false"
                    ? `${t("False")} · `
                    : ""}
                {t(taskEdgeConditionLabel(edge.condition))}
                {edge.payloadMap && Object.keys(edge.payloadMap).length > 0
                  ? ` (${Object.keys(edge.payloadMap).length})`
                  : ""}
              </button>
            );
          })}

          {graph.nodes.map((node) => {
            const trace = traceMap.get(node.id);
            const selected = node.id === selectedNodeId;
            return (
              <div
                key={node.id}
                data-node-id={node.id}
                role="button"
                tabIndex={0}
                aria-pressed={selected}
                className={`tsk-cnode is-kind-${node.kind} ${selected ? "is-selected" : ""} ${trace ? traceTone(trace.status) : ""}`}
                style={{ left: node.x, top: node.y, width: NODE_WIDTH }}
                onPointerDown={(e) => onNodePointerDown(e, node)}
                onPointerMove={onNodePointerMove}
                onPointerUp={onNodePointerUp}
                onClick={(e) => {
                  e.stopPropagation();
                  setSelectedNodeId(node.id);
                  setSelectedEdgeId("");
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    setSelectedNodeId(node.id);
                    setSelectedEdgeId("");
                  }
                }}
              >
                <span
                  className="tsk-port tsk-port-in"
                  data-port="in"
                  aria-hidden="true"
                />

                <div className="tsk-cnode-head">
                  <span className="tsk-cnode-kind">
                    <NodeKindIcon kind={node.kind} />
                    <span>{t(nodeKindLabel(node.kind))}</span>
                  </span>
                  {trace && (
                    <span
                      className={`tsk-cnode-trace f-mono ${traceTone(trace.status)}`}
                    >
                      <span
                        className={`tsk-dot ${traceTone(trace.status)}`}
                        aria-hidden="true"
                      />
                      <span>{trace.durationMs}ms</span>
                    </span>
                  )}
                </div>

                <div className="tsk-cnode-title">{node.label}</div>

                <div className="tsk-cnode-sub">
                  {trace?.summary ||
                    node.subtype ||
                    t(nodeKindLabel(node.kind))}
                </div>

                <button
                  type="button"
                  className="tsk-port tsk-port-out"
                  data-port="out"
                  aria-label={`${t("Connect output")}: ${node.label}`}
                  title={t("Connect output")}
                  onPointerDown={(e) => onOutputPortPointerDown(e, node)}
                  onClick={(e) => e.stopPropagation()}
                />
              </div>
            );
          })}
        </div>
      </div>

      {selectedNode && (
        <div className="tsk-canvas-inspector" aria-label={t("Node settings")}>
          <div className="tsk-canvas-insp-fields">
            <label className="tsk-insp-field">
              <span>{t("Label")}</span>
              <input
                type="text"
                value={selectedNode.label}
                onChange={(e) => updateSelectedNode({ label: e.target.value })}
              />
            </label>

            <label className="tsk-insp-field">
              <span>{t("Subtype")}</span>
              <input
                type="text"
                value={selectedNode.subtype ?? ""}
                onChange={(e) =>
                  updateSelectedNode({ subtype: e.target.value })
                }
              />
            </label>

            {selectedNode.kind === "data" && (
              <>
                <label className="tsk-insp-field">
                  <span>{t("Venue")}</span>
                  <input
                    type="text"
                    value={String(selectedNode.config?.venue ?? "")}
                    onChange={(e) =>
                      updateSelectedNodeConfig("venue", e.target.value)
                    }
                  />
                </label>
                <label className="tsk-insp-field">
                  <span>{t("Symbol")}</span>
                  <input
                    type="text"
                    value={String(selectedNode.config?.symbol ?? "")}
                    onChange={(e) =>
                      updateSelectedNodeConfig("symbol", e.target.value)
                    }
                  />
                </label>
              </>
            )}

            {selectedNode.kind === "condition" &&
              selectedNode.subtype === "dip_filter" && (
                <label className="tsk-insp-field">
                  <span>{t("Dip %")}</span>
                  <input
                    type="number"
                    step="0.25"
                    min="0.1"
                    max="50"
                    value={Number(selectedNode.config?.dipPct ?? 2.0)}
                    onChange={(e) =>
                      updateSelectedNodeConfig(
                        "dipPct",
                        Number(e.target.value) || 0.5,
                      )
                    }
                  />
                </label>
              )}

            {selectedNode.kind === "trigger" &&
              selectedNode.subtype === "webhook" && (
                <label className="tsk-insp-field">
                  <span>{t("Event filter")}</span>
                  <input
                    type="text"
                    placeholder="webhook.tradingview"
                    value={String(
                      selectedNode.config?.eventFilter ?? "webhook.tradingview",
                    )}
                    onChange={(e) =>
                      updateSelectedNodeConfig("eventFilter", e.target.value)
                    }
                  />
                </label>
              )}

            {selectedNode.kind === "trigger" &&
              selectedNode.subtype === "news_event" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Category")}</span>
                    <input
                      type="text"
                      placeholder="macro, crypto, policy"
                      value={String(selectedNode.config?.category ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("category", e.target.value)
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Catalyst")}</span>
                    <input
                      type="text"
                      placeholder="exploit, earnings, regulatory"
                      value={String(selectedNode.config?.catalyst ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("catalyst", e.target.value)
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Min credibility")}</span>
                    <input
                      type="number"
                      min="0"
                      max="100"
                      value={Number(selectedNode.config?.minCredibility ?? 65)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "minCredibility",
                          Number(e.target.value) || 0,
                        )
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "trigger" &&
              selectedNode.subtype === "prediction_shift" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Min shift %")}</span>
                    <input
                      type="number"
                      step="1"
                      min="1"
                      max="50"
                      value={Number(selectedNode.config?.minShiftPct ?? 10)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "minShiftPct",
                          Number(e.target.value) || 5,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Query")}</span>
                    <input
                      type="text"
                      placeholder="FOMC, BTC, ETF"
                      value={String(selectedNode.config?.query ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("query", e.target.value)
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "condition" &&
              selectedNode.subtype === "news_gate" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Min credibility")}</span>
                    <input
                      type="number"
                      min="0"
                      max="100"
                      value={Number(selectedNode.config?.minCredibility ?? 70)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "minCredibility",
                          Number(e.target.value) || 0,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Min publishers")}</span>
                    <input
                      type="number"
                      min="1"
                      max="20"
                      value={Number(selectedNode.config?.minPublishers ?? 2)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "minPublishers",
                          Number(e.target.value) || 1,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Max age (s)")}</span>
                    <input
                      type="number"
                      min="10"
                      max="86400"
                      value={Number(selectedNode.config?.maxAgeSec ?? 300)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "maxAgeSec",
                          Number(e.target.value) || 60,
                        )
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "condition" &&
              selectedNode.subtype === "priced_in_guard" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Max Yes prob")}</span>
                    <input
                      type="number"
                      step="0.05"
                      min="0.1"
                      max="0.99"
                      value={Number(selectedNode.config?.maxYesProb ?? 0.9)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "maxYesProb",
                          Number(e.target.value) || 0.9,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Max ATR mult")}</span>
                    <input
                      type="number"
                      step="0.25"
                      min="0.5"
                      max="10"
                      value={Number(selectedNode.config?.maxAtrMult ?? 2.5)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "maxAtrMult",
                          Number(e.target.value) || 2.5,
                        )
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "condition" &&
              selectedNode.subtype === "orderflow_confirm" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Side")}</span>
                    <select
                      value={String(selectedNode.config?.side ?? "buy")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("side", e.target.value)
                      }
                    >
                      <option value="buy">{t("Buy")}</option>
                      <option value="sell">{t("Sell")}</option>
                    </select>
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Min CVD USD")}</span>
                    <input
                      type="number"
                      min="0"
                      value={Number(selectedNode.config?.minAbsCvdUsd ?? 10000)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "minAbsCvdUsd",
                          Number(e.target.value) || 0,
                        )
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "condition" &&
              selectedNode.subtype === "fasedscript" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Script ID")}</span>
                    <input
                      type="text"
                      placeholder="ema-rsi-trend"
                      value={String(selectedNode.config?.scriptId ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("scriptId", e.target.value)
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Eval mode")}</span>
                    <select
                      value={String(
                        selectedNode.config?.evalMode ?? "bar_close",
                      )}
                      onChange={(e) =>
                        updateSelectedNodeConfig("evalMode", e.target.value)
                      }
                    >
                      <option value="bar_close">
                        {t("Bar close (non-repainting)")}
                      </option>
                      <option value="live_tick">{t("Live tick")}</option>
                    </select>
                  </label>
                </>
              )}

            {selectedNode.kind === "condition" &&
              selectedNode.subtype !== "dip_filter" &&
              selectedNode.subtype !== "fasedscript" &&
              selectedNode.subtype !== "news_gate" &&
              selectedNode.subtype !== "priced_in_guard" &&
              selectedNode.subtype !== "orderflow_confirm" && (
                <label className="tsk-insp-field">
                  <span>{t("Min urgency")}</span>
                  <input
                    type="number"
                    step="0.05"
                    min="0"
                    max="1"
                    value={Number(selectedNode.config?.minUrgency ?? 0.7)}
                    onChange={(e) =>
                      updateSelectedNodeConfig(
                        "minUrgency",
                        Number(e.target.value) || 0,
                      )
                    }
                  />
                </label>
              )}

            {selectedNode.kind === "action" &&
              selectedNode.subtype === "trade_order" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Side")}</span>
                    <select
                      value={String(selectedNode.config?.side ?? "buy")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("side", e.target.value)
                      }
                    >
                      <option value="buy">{t("Buy")}</option>
                      <option value="sell">{t("Sell")}</option>
                    </select>
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Notional USD")}</span>
                    <input
                      type="number"
                      min="10"
                      value={Number(selectedNode.config?.notionalUsd ?? 250)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "notionalUsd",
                          Number(e.target.value) || 250,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Order type")}</span>
                    <select
                      value={String(selectedNode.config?.orderType ?? "market")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("orderType", e.target.value)
                      }
                    >
                      <option value="market">{t("Market")}</option>
                      <option value="limit">{t("Limit")}</option>
                    </select>
                  </label>
                </>
              )}

            {selectedNode.kind === "ai_governor" &&
              selectedNode.subtype === "news_thesis" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Min materiality")}</span>
                    <input
                      type="number"
                      min="0"
                      max="100"
                      value={Number(selectedNode.config?.minMateriality ?? 60)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "minMateriality",
                          Number(e.target.value) || 60,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Skeptic veto")}</span>
                    <input
                      type="checkbox"
                      checked={Boolean(selectedNode.config?.skeptic)}
                      onChange={(e) =>
                        updateSelectedNodeConfig("skeptic", e.target.checked)
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "action" &&
              selectedNode.subtype === "risk_action" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Risk mode")}</span>
                    <select
                      value={String(
                        selectedNode.config?.riskMode ?? "flatten_symbol",
                      )}
                      onChange={(e) =>
                        updateSelectedNodeConfig("riskMode", e.target.value)
                      }
                    >
                      <option value="flatten_symbol">
                        {t("Flatten symbol")}
                      </option>
                      <option value="tighten_stops">
                        {t("Tighten stops")}
                      </option>
                      <option value="pause_bots">{t("Pause bots")}</option>
                    </select>
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Symbol")}</span>
                    <input
                      type="text"
                      placeholder="BTC"
                      value={String(selectedNode.config?.symbol ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("symbol", e.target.value)
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "action" &&
              selectedNode.subtype === "polymarket_order" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Market ID")}</span>
                    <input
                      type="text"
                      placeholder="poly_fed_cut"
                      value={String(selectedNode.config?.marketId ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("marketId", e.target.value)
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Outcome")}</span>
                    <select
                      value={String(selectedNode.config?.outcome ?? "YES")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("outcome", e.target.value)
                      }
                    >
                      <option value="YES">YES</option>
                      <option value="NO">NO</option>
                    </select>
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Notional USD")}</span>
                    <input
                      type="number"
                      min="1"
                      value={Number(selectedNode.config?.notionalUsd ?? 50)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "notionalUsd",
                          Number(e.target.value) || 50,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Max spread %")}</span>
                    <input
                      type="number"
                      step="0.5"
                      min="0.5"
                      max="25"
                      value={Number(selectedNode.config?.maxSpreadPct ?? 8)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "maxSpreadPct",
                          Number(e.target.value) || 8,
                        )
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "ai_governor" &&
              selectedNode.subtype !== "news_thesis" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Provider")}</span>
                    <select
                      value={String(selectedNode.config?.provider ?? "auto")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("provider", e.target.value)
                      }
                    >
                      <option value="auto">{t("Auto")}</option>
                      <option value="xai">xAI (Grok)</option>
                      <option value="openai">OpenAI</option>
                      <option value="anthropic">Anthropic</option>
                      <option value="gemini">Gemini</option>
                      <option value="openrouter">OpenRouter</option>
                    </select>
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Model")}</span>
                    <input
                      type="text"
                      placeholder="grok-3"
                      value={String(selectedNode.config?.model ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("model", e.target.value)
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Prompt")}</span>
                    <textarea
                      rows={3}
                      value={String(selectedNode.config?.prompt ?? "")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("prompt", e.target.value)
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Fail closed")}</span>
                    <input
                      type="checkbox"
                      checked={selectedNode.config?.failClosed !== false}
                      onChange={(e) =>
                        updateSelectedNodeConfig("failClosed", e.target.checked)
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "action" &&
              selectedNode.subtype === "grid_ladder" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Lower price")}</span>
                    <input
                      type="number"
                      min="0"
                      step="any"
                      value={Number(selectedNode.config?.lowerPrice ?? 0)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "lowerPrice",
                          Number(e.target.value) || 0,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Upper price")}</span>
                    <input
                      type="number"
                      min="0"
                      step="any"
                      value={Number(selectedNode.config?.upperPrice ?? 0)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "upperPrice",
                          Number(e.target.value) || 0,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Levels")}</span>
                    <input
                      type="number"
                      min="2"
                      max="20"
                      value={Number(selectedNode.config?.levels ?? 6)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "levels",
                          Math.min(
                            20,
                            Math.max(2, Number(e.target.value) || 6),
                          ),
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Total USD")}</span>
                    <input
                      type="number"
                      min="10"
                      value={Number(selectedNode.config?.totalUsd ?? 1000)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "totalUsd",
                          Number(e.target.value) || 1000,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Bias")}</span>
                    <select
                      value={String(selectedNode.config?.side ?? "neutral")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("side", e.target.value)
                      }
                    >
                      <option value="neutral">{t("Neutral")}</option>
                      <option value="buy">{t("Long")}</option>
                      <option value="short">{t("Short")}</option>
                    </select>
                  </label>
                </>
              )}

            {selectedNode.kind === "action" &&
              selectedNode.subtype === "dca_buy" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Amount USD")}</span>
                    <input
                      type="number"
                      min="10"
                      value={Number(selectedNode.config?.amountUsd ?? 100)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "amountUsd",
                          Number(e.target.value) || 100,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Dip %")}</span>
                    <input
                      type="number"
                      min="0.1"
                      step="0.1"
                      value={Number(selectedNode.config?.dipPct ?? 2.0)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "dipPct",
                          Number(e.target.value) || 2.0,
                        )
                      }
                    />
                  </label>
                </>
              )}

            {selectedNode.kind === "action" &&
              selectedNode.subtype === "twap_order" && (
                <>
                  <label className="tsk-insp-field">
                    <span>{t("Side")}</span>
                    <select
                      value={String(selectedNode.config?.side ?? "buy")}
                      onChange={(e) =>
                        updateSelectedNodeConfig("side", e.target.value)
                      }
                    >
                      <option value="buy">{t("Buy")}</option>
                      <option value="sell">{t("Sell")}</option>
                    </select>
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Total USD")}</span>
                    <input
                      type="number"
                      min="10"
                      value={Number(selectedNode.config?.totalUsd ?? 500)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "totalUsd",
                          Number(e.target.value) || 500,
                        )
                      }
                    />
                  </label>
                  <label className="tsk-insp-field">
                    <span>{t("Slices")}</span>
                    <input
                      type="number"
                      min="2"
                      max="24"
                      value={Number(selectedNode.config?.slices ?? 6)}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "slices",
                          Math.min(
                            24,
                            Math.max(2, Number(e.target.value) || 6),
                          ),
                        )
                      }
                    />
                  </label>
                </>
              )}

            {connectableTargets.length > 0 && (
              <div className="tsk-insp-connect">
                <label className="tsk-insp-field">
                  <span>{t("Connect to")}</span>
                  <select
                    value={connectTargetId}
                    onChange={(e) => setConnectTargetId(e.target.value)}
                  >
                    <option value="">{t("Select target node")}</option>
                    {connectableTargets.map((n) => (
                      <option key={n.id} value={n.id}>
                        {n.label}
                      </option>
                    ))}
                  </select>
                </label>
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={!connectTargetId}
                  onClick={() => {
                    tryAddEdge(selectedNode.id, connectTargetId);
                    setConnectTargetId("");
                  }}
                >
                  {t("Add")}
                </button>
              </div>
            )}
          </div>

          <div className="tsk-canvas-insp-actions">
            {graph.nodes.length > 1 && (
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Remove node")}
                title={t("Remove node")}
                onClick={removeSelectedNode}
              >
                <Trash2 size={14} aria-hidden="true" />
              </button>
            )}
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Close inspector")}
              onClick={() => setSelectedNodeId("")}
            >
              <X size={14} aria-hidden="true" />
            </button>
          </div>
        </div>
      )}

      {selectedEdge && (
        <div className="tsk-canvas-inspector" aria-label={t("Edge settings")}>
          <div className="tsk-canvas-insp-fields">
            <label className="tsk-insp-field">
              <span>{t("Edge condition")}</span>
              <select
                value={selectedEdge.condition}
                onChange={(e) =>
                  updateSelectedEdgeCondition(e.target.value as EdgeCondition)
                }
              >
                <option value="on_signal">{t("When signal fires")}</option>
                <option value="on_success">{t("On success")}</option>
                <option value="on_false">{t("On false (else)")}</option>
                <option value="on_threshold">{t("On threshold")}</option>
                <option value="on_failure">{t("On failure")}</option>
                <option value="always">{t("Always")}</option>
              </select>
            </label>
            <label className="tsk-insp-field">
              <span>{t("Branch / Port")}</span>
              <select
                value={selectedEdge.sourcePort ?? ""}
                onChange={(e) =>
                  updateSelectedEdge({
                    sourcePort: (e.target.value || undefined) as
                      "out" | "true" | "false" | undefined,
                  })
                }
              >
                <option value="">{t("Auto")}</option>
                <option value="true">{t("True")}</option>
                <option value="false">{t("False")}</option>
              </select>
            </label>
            <div className="tsk-insp-field">
              <span>{t("Payload map")}</span>
              <div className="tsk-payload-map-list">
                {Object.entries(selectedEdge.payloadMap ?? {}).map(
                  ([k, expr], idx) => (
                    <div key={`${k}-${idx}`} className="tsk-payload-map-row">
                      <input
                        type="text"
                        aria-label={t("Field key")}
                        placeholder="key"
                        value={k}
                        onChange={(e) => {
                          const next = { ...(selectedEdge.payloadMap ?? {}) };
                          const val = next[k] ?? "";
                          delete next[k];
                          const nextKey = e.target.value.trim();
                          if (nextKey) next[nextKey] = val;
                          updateSelectedEdge({
                            payloadMap:
                              Object.keys(next).length > 0 ? next : undefined,
                          });
                        }}
                      />
                      <input
                        type="text"
                        aria-label={t("JSONPath")}
                        placeholder="$.signalSide"
                        value={expr}
                        onChange={(e) => {
                          const next = {
                            ...(selectedEdge.payloadMap ?? {}),
                            [k]: e.target.value,
                          };
                          updateSelectedEdge({ payloadMap: next });
                        }}
                      />
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={t("Remove")}
                        onClick={() => {
                          const next = { ...(selectedEdge.payloadMap ?? {}) };
                          delete next[k];
                          updateSelectedEdge({
                            payloadMap:
                              Object.keys(next).length > 0 ? next : undefined,
                          });
                        }}
                      >
                        <X size={12} aria-hidden="true" />
                      </button>
                    </div>
                  ),
                )}
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => {
                    const cur = selectedEdge.payloadMap ?? {};
                    const key = `field_${Object.keys(cur).length + 1}`;
                    updateSelectedEdge({
                      payloadMap: { ...cur, [key]: "$.summary" },
                    });
                  }}
                >
                  {t("Add")}
                </button>
              </div>
            </div>
          </div>
          <div className="tsk-canvas-insp-actions">
            <button
              type="button"
              className="wt-btn-soft is-danger"
              onClick={removeSelectedEdge}
            >
              {t("Delete wire")}
            </button>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Close inspector")}
              onClick={() => setSelectedEdgeId("")}
            >
              <X size={14} aria-hidden="true" />
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
