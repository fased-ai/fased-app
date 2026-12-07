import { useMemo, useState } from "react";
import { Plus, RotateCcw } from "../../icons";
import type { OsintEdge, OsintNode, TokenClusterGroup } from "../../wallets";

interface PositionedNode {
  node: OsintNode;
  x: number;
  y: number;
  r: number;
  clusterColorIdx?: number;
}

const STAGE_W = 840;
const STAGE_H = 440;
const CX = STAGE_W / 2;
const CY = STAGE_H / 2;

function computeBubbleLayout(
  mode: "wallet-flow" | "token-map",
  nodes: OsintNode[],
  edges: OsintEdge[],
  clusters: TokenClusterGroup[],
): PositionedNode[] {
  if (nodes.length === 0) return [];
  const clusterIdxMap = new Map<string, number>();
  const clusterOrder = new Map<string, number>();
  clusters.forEach((cg, idx) => {
    clusterIdxMap.set(cg.id, cg.colorIndex % 5);
    clusterOrder.set(cg.id, idx);
  });

  if (mode === "wallet-flow") {
    const center = nodes.find((n) => n.category === "center") ?? nodes[0];
    const others = nodes.filter((n) => n.id !== center.id);
    const maxVol = Math.max(
      1,
      ...others.map((n) => (n.volumeSol || 0) + (n.volumeUsd || 0) / 150),
    );
    const out: PositionedNode[] = [{ node: center, x: CX, y: CY, r: 34 }];
    const nCount = others.length;
    others.forEach((n, idx) => {
      const score = (n.volumeSol || 0) + (n.volumeUsd || 0) / 150;
      const r = Math.max(15, Math.min(28, 15 + Math.sqrt(score / maxVol) * 13));
      let angle = (idx / Math.max(1, nCount)) * Math.PI * 2 - Math.PI / 2;
      let dist = 148 + (idx % 2) * 26;
      if (n.category === "funder") {
        angle = -Math.PI;
        dist = 195;
      }
      out.push({
        node: n,
        x: CX + Math.cos(angle) * dist,
        y: CY + Math.sin(angle) * dist,
        r,
      });
    });

    // Deterministic collision separation keeping center anchored
    for (let iter = 0; iter < 40; iter++) {
      for (let i = 1; i < out.length; i++) {
        for (let j = i + 1; j < out.length; j++) {
          const dx = out[j].x - out[i].x;
          const dy = out[j].y - out[i].y;
          const dist = Math.hypot(dx, dy) || 1;
          const minD = out[i].r + out[j].r + 18;
          if (dist < minD) {
            const push = (minD - dist) * 0.45;
            out[i].x -= (dx / dist) * push;
            out[i].y -= (dy / dist) * push;
            out[j].x += (dx / dist) * push;
            out[j].y += (dy / dist) * push;
          }
        }
        out[i].x = Math.max(
          out[i].r + 18,
          Math.min(STAGE_W - out[i].r - 18, out[i].x),
        );
        out[i].y = Math.max(
          out[i].r + 18,
          Math.min(STAGE_H - out[i].r - 18, out[i].y),
        );
      }
    }
    return out;
  }

  // Token Bubble Map: group clustered holders near their island center, unclustered around ring
  const maxPct = Math.max(1, ...nodes.map((n) => n.pctSupply || 0));
  const cTotal = Math.max(1, clusters.length);
  const clusterAnchor = (cId?: string): { ax: number; ay: number } | null => {
    if (!cId || !clusterOrder.has(cId)) return null;
    const idx = clusterOrder.get(cId) ?? 0;
    const angle = (idx / cTotal) * Math.PI * 2 - Math.PI / 3;
    const radius = cTotal === 1 ? 0 : 120;
    return {
      ax: CX + Math.cos(angle) * radius,
      ay: CY + Math.sin(angle) * radius,
    };
  };

  let soloIdx = 0;
  const soloNodes = nodes.filter((n) => !n.clusterId);
  const out: PositionedNode[] = nodes.map((n) => {
    const pct = n.pctSupply || 0.4;
    const r = Math.max(13, Math.min(42, 13 + Math.sqrt(pct / maxPct) * 29));
    const anc = clusterAnchor(n.clusterId);
    let x = CX;
    let y = CY;
    if (anc) {
      const mIdx =
        clusters
          .find((c) => c.id === n.clusterId)
          ?.members.indexOf(n.address) ?? 0;
      const mTotal =
        clusters.find((c) => c.id === n.clusterId)?.members.length ?? 1;
      const a = (mIdx / Math.max(1, mTotal)) * Math.PI * 2;
      x = anc.ax + Math.cos(a) * (mTotal > 1 ? 48 : 0);
      y = anc.ay + Math.sin(a) * (mTotal > 1 ? 48 : 0);
    } else {
      const a = (soloIdx / Math.max(1, soloNodes.length)) * Math.PI * 2;
      const d = n.category === "lp" || n.category === "burn" ? 168 : 146;
      x = CX + Math.cos(a) * d;
      y = CY + Math.sin(a) * d;
      soloIdx++;
    }
    return {
      node: n,
      x,
      y,
      r,
      clusterColorIdx: n.clusterId ? clusterIdxMap.get(n.clusterId) : undefined,
    };
  });

  // Gentle edge spring + circle collision packing
  const posById = new Map(out.map((p) => [p.node.id, p]));
  for (let iter = 0; iter < 55; iter++) {
    for (const e of edges) {
      const a = posById.get(e.source);
      const b = posById.get(e.target);
      if (!a || !b) continue;
      const dx = b.x - a.x;
      const dy = b.y - a.y;
      const dist = Math.hypot(dx, dy) || 1;
      const ideal = a.r + b.r + 22;
      if (dist > ideal) {
        const pull = (dist - ideal) * 0.08;
        a.x += (dx / dist) * pull;
        a.y += (dy / dist) * pull;
        b.x -= (dx / dist) * pull;
        b.y -= (dy / dist) * pull;
      }
    }
    for (let i = 0; i < out.length; i++) {
      for (let j = i + 1; j < out.length; j++) {
        const dx = out[j].x - out[i].x;
        const dy = out[j].y - out[i].y;
        const dist = Math.hypot(dx, dy) || 1;
        const minD = out[i].r + out[j].r + 12;
        if (dist < minD) {
          const push = (minD - dist) * 0.5;
          out[i].x -= (dx / dist) * push;
          out[i].y -= (dy / dist) * push;
          out[j].x += (dx / dist) * push;
          out[j].y += (dy / dist) * push;
        }
      }
      out[i].x = Math.max(
        out[i].r + 18,
        Math.min(STAGE_W - out[i].r - 18, out[i].x),
      );
      out[i].y = Math.max(
        out[i].r + 18,
        Math.min(STAGE_H - out[i].r - 18, out[i].y),
      );
    }
  }
  return out;
}

export function OsintBubbleGraph({
  mode,
  nodes,
  edges,
  clusters = [],
  selectedNodeId,
  selectedClusterId,
  t,
  onSelectNode,
  onSelectEdge,
}: {
  mode: "wallet-flow" | "token-map";
  nodes: OsintNode[];
  edges: OsintEdge[];
  clusters?: TokenClusterGroup[];
  selectedNodeId?: string;
  selectedClusterId?: string;
  t: (key: string) => string;
  onSelectNode: (node: OsintNode) => void;
  onSelectEdge?: (edge: OsintEdge) => void;
}) {
  const [zoom, setZoom] = useState(1);

  const placed = useMemo(
    () => computeBubbleLayout(mode, nodes, edges, clusters),
    [mode, nodes, edges, clusters],
  );
  const posById = useMemo(
    () => new Map(placed.map((p) => [p.node.id, p])),
    [placed],
  );

  const vw = STAGE_W / zoom;
  const vh = STAGE_H / zoom;
  const vx = (STAGE_W - vw) / 2;
  const vy = (STAGE_H - vh) / 2;

  return (
    <div className="wt-bubble-stage">
      <div className="wt-bubble-head">
        <div className="wt-bubble-legend">
          {mode === "wallet-flow" ? (
            <>
              <span className="wt-leg-item is-center">{t("Target")}</span>
              <span className="wt-leg-item is-funder">
                {t("Origin Funder")}
              </span>
              <span className="wt-leg-item is-inflow">{t("Inflow")}</span>
              <span className="wt-leg-item is-outflow">{t("Outflow")}</span>
              <span className="wt-leg-item is-entity">{t("DEX / Entity")}</span>
            </>
          ) : (
            <>
              <span className="wt-leg-item is-cluster">
                {t("Connected Cluster")}
              </span>
              <span className="wt-leg-item is-holder">{t("Independent")}</span>
              <span className="wt-leg-item is-lp">{t("DEX LP")}</span>
              <span className="wt-leg-item is-cex">{t("CEX")}</span>
              <span className="wt-leg-item is-burn">{t("Burn")}</span>
            </>
          )}
        </div>
        <div className="wt-whero-actions">
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Zoom out")}
            onClick={() =>
              setZoom((z) => Math.max(0.75, +(z - 0.15).toFixed(2)))
            }
          >
            <span>−</span>
          </button>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Zoom in")}
            onClick={() =>
              setZoom((z) => Math.min(1.6, +(z + 0.15).toFixed(2)))
            }
          >
            <Plus size={12} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Reset zoom")}
            onClick={() => setZoom(1)}
          >
            <RotateCcw size={12} aria-hidden="true" />
          </button>
        </div>
      </div>

      <svg
        className="wt-bubble-svg"
        viewBox={`${vx} ${vy} ${vw} ${vh}`}
        role="img"
        aria-label={
          mode === "wallet-flow"
            ? t("Wallet activity flow graph")
            : t("Token holder cluster bubble map")
        }
      >
        <defs>
          <marker
            id="wt-arrow-in"
            viewBox="0 0 10 10"
            refX="8"
            refY="5"
            markerWidth="6"
            markerHeight="6"
            orient="auto-start-reverse"
          >
            <path d="M 0 1 L 10 5 L 0 9 z" className="wt-arrow-head is-in" />
          </marker>
          <marker
            id="wt-arrow-out"
            viewBox="0 0 10 10"
            refX="8"
            refY="5"
            markerWidth="6"
            markerHeight="6"
            orient="auto-start-reverse"
          >
            <path d="M 0 1 L 10 5 L 0 9 z" className="wt-arrow-head is-out" />
          </marker>
        </defs>

        {edges.map((e, idx) => {
          const a = posById.get(e.source);
          const b = posById.get(e.target);
          if (!a || !b) return null;
          const dx = b.x - a.x;
          const dy = b.y - a.y;
          const dist = Math.hypot(dx, dy) || 1;
          const ux = dx / dist;
          const uy = dy / dist;
          const x1 = a.x + ux * (a.r + 3);
          const y1 = a.y + uy * (a.r + 3);
          const x2 = b.x - ux * (b.r + 4);
          const y2 = b.y - uy * (b.r + 4);
          const mx = (x1 + x2) / 2 - uy * ((idx % 2 === 0 ? 1 : -1) * 14);
          const my = (y1 + y2) / 2 + ux * ((idx % 2 === 0 ? 1 : -1) * 14);
          const highlighted =
            selectedNodeId &&
            (e.source === selectedNodeId || e.target === selectedNodeId);
          return (
            <g
              key={e.id}
              className={`wt-bubble-edge is-${e.direction}${highlighted ? " is-active" : ""}`}
              onClick={() => onSelectEdge?.(e)}
            >
              <path
                d={`M ${x1.toFixed(1)} ${y1.toFixed(1)} Q ${mx.toFixed(1)} ${my.toFixed(1)} ${x2.toFixed(1)} ${y2.toFixed(1)}`}
                fill="none"
                markerEnd={
                  e.direction === "in"
                    ? "url(#wt-arrow-in)"
                    : e.direction === "out"
                      ? "url(#wt-arrow-out)"
                      : undefined
                }
              />
              {e.label && (
                <text x={mx} y={my - 4} className="wt-bubble-edge-label">
                  {e.label}
                </text>
              )}
            </g>
          );
        })}

        {placed.map((p) => {
          const isSel =
            selectedNodeId === p.node.id ||
            (selectedClusterId && p.node.clusterId === selectedClusterId);
          const cls = [
            "wt-bubble-node",
            `is-${p.node.category}`,
            p.clusterColorIdx !== undefined
              ? `is-cluster-${p.clusterColorIdx}`
              : "",
            isSel ? "is-selected" : "",
          ]
            .filter(Boolean)
            .join(" ");
          const metric =
            p.node.pctSupply !== undefined && p.node.pctSupply > 0
              ? `${p.node.pctSupply.toFixed(1)}%`
              : p.node.volumeSol && p.node.volumeSol > 0
                ? `${p.node.volumeSol.toFixed(1)}`
                : p.node.balanceHuman || "";
          return (
            <g
              key={p.node.id}
              className={cls}
              transform={`translate(${p.x.toFixed(1)}, ${p.y.toFixed(1)})`}
              role="button"
              tabIndex={0}
              aria-label={`${p.node.label} ${metric}`}
              onClick={() => onSelectNode(p.node)}
              onKeyDown={(ev) => {
                if (ev.key === "Enter" || ev.key === " ") {
                  ev.preventDefault();
                  onSelectNode(p.node);
                }
              }}
            >
              <circle r={p.r} />
              {metric && p.r >= 18 && (
                <text y={3} className="wt-bubble-val">
                  {metric}
                </text>
              )}
              <text y={p.r + 12} className="wt-bubble-lbl">
                {p.node.label.length > 16
                  ? `${p.node.label.slice(0, 14)}…`
                  : p.node.label}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
