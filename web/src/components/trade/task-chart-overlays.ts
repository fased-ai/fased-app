import {
  baseAssetFromSymbol,
  type ChartTaskGridLevel,
  type ChartTaskOverlay,
} from "../../market-data";
import type { UniversalTask } from "../../tasks";

function normalizeEpochSec(raw: number | undefined): number | undefined {
  if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) {
    return undefined;
  }
  return raw > 1e12 ? Math.floor(raw / 1000) : Math.floor(raw);
}

function buildGridLevels(
  cfg: Record<string, unknown>,
  markPrice: number,
): ChartTaskGridLevel[] {
  let lower = Number(cfg.lowerPrice ?? 0);
  let upper = Number(cfg.upperPrice ?? 0);
  if (
    (!Number.isFinite(lower) ||
      lower <= 0 ||
      !Number.isFinite(upper) ||
      upper <= 0) &&
    markPrice > 0
  ) {
    lower = markPrice * 0.95;
    upper = markPrice * 1.05;
  }
  if (
    !Number.isFinite(lower) ||
    !Number.isFinite(upper) ||
    upper <= lower ||
    lower <= 0
  ) {
    return [];
  }
  const rawLevels = Number(cfg.levels ?? 6);
  const levels = Number.isFinite(rawLevels)
    ? Math.max(2, Math.min(20, Math.round(rawLevels)))
    : 6;
  const sideMode = String(cfg.side ?? "neutral")
    .trim()
    .toLowerCase();
  const out: ChartTaskGridLevel[] = [];
  for (let i = 0; i < levels; i += 1) {
    const price = lower + ((upper - lower) * i) / (levels - 1);
    let side: "buy" | "sell";
    if (sideMode === "buy") side = "buy";
    else if (sideMode === "sell") side = "sell";
    else if (markPrice > 0) side = price <= markPrice ? "buy" : "sell";
    else side = i < levels / 2 ? "buy" : "sell";
    out.push({ price, side });
  }
  return out;
}

export function buildChartTaskOverlays(
  tasks: UniversalTask[],
  _venue: string,
  symbol: string,
  markPrice: number,
): ChartTaskOverlay[] {
  const targetBase = baseAssetFromSymbol(symbol);
  if (!targetBase || !Array.isArray(tasks) || tasks.length === 0) return [];

  const out: ChartTaskOverlay[] = [];
  for (const task of tasks) {
    if (task.goalDomain !== "trading") continue;
    if (task.status === "killed" || task.status === "stopped") continue;
    const isRelevantState =
      task.status === "active" ||
      task.status === "paused" ||
      Boolean(task.workflowGraph?.nodes?.length);
    if (!isRelevantState) continue;

    const nodes = task.workflowGraph?.nodes ?? [];
    const boundSym = task.executionBinding?.symbol?.trim() || "";
    const nodeSym =
      nodes
        .map((n) =>
          typeof n.config?.symbol === "string" ? n.config.symbol.trim() : "",
        )
        .find(Boolean) || "";
    const effectiveSym = boundSym || nodeSym;
    if (!effectiveSym || baseAssetFromSymbol(effectiveSym) !== targetBase) {
      continue;
    }

    const gridLevels: ChartTaskGridLevel[] = [];
    const highlights: string[] = [];
    for (const node of nodes) {
      if (node.kind === "action" && node.subtype === "grid_ladder") {
        gridLevels.push(...buildGridLevels(node.config ?? {}, markPrice));
        highlights.push("Grid");
      } else if (node.kind === "action" && node.subtype === "dca_buy") {
        highlights.push("DCA");
      } else if (node.kind === "action" && node.subtype === "twap_order") {
        highlights.push("TWAP");
      } else if (node.kind === "ai_governor") {
        highlights.push(
          typeof node.config?.provider === "string" &&
            node.config.provider === "xai"
            ? "Grok"
            : "AI",
        );
      }
    }

    out.push({
      taskId: task.id,
      name: task.name,
      status: task.status,
      symbol: effectiveSym,
      lastRunAt: normalizeEpochSec(task.lastRunAt),
      decisionSummary:
        highlights.length > 0
          ? Array.from(new Set(highlights)).join(" · ")
          : undefined,
      gridLevels: gridLevels.length > 0 ? gridLevels : undefined,
    });
  }
  return out;
}

// One layout per paint. Keep timed labels over their candle and let undated
// labels fill the available gaps, starting a new row only on collision.
export function createTaskLabelLayout(width: number) {
  const rows: { left: number; right: number }[][] = [];
  return (labelWidth: number, runX?: number) => {
    const rightmost = Math.max(6, width - labelWidth - 6);
    const start =
      runX === undefined
        ? Math.min(8, rightmost)
        : Math.max(6, Math.min(rightmost, runX - labelWidth / 2));
    for (let i = 0; ; i++) {
      const row = (rows[i] ??= []);
      let x = start;
      let slot = 0;
      while (slot < row.length && row[slot].left < x + labelWidth + 6) {
        x = Math.max(x, row[slot].right + 6);
        slot++;
      }
      if (x > rightmost || (runX !== undefined && x !== start)) continue;
      row.splice(slot, 0, { left: x, right: x + labelWidth });
      return { x, y: 42 + i * 20 };
    }
  };
}
