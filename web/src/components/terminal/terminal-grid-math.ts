export const TERMINAL_GRID_COLS = 24;
export const TERMINAL_GRID_VIEWPORT_ROWS = 24;
export const TERMINAL_MIN_PANE_W = 4;
export const TERMINAL_MIN_PANE_H = 4;
export const TERMINAL_MAX_GRID_ROWS = 64;

export interface GridRect {
  instanceId: string;
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface GridBoundsOptions {
  cols?: number;
  minW?: number;
  minH?: number;
  maxRows?: number;
}

export function clampGridInt(v: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, Math.round(v)));
}

export function gridPanesOverlap(
  a: Pick<GridRect, "x" | "y" | "w" | "h">,
  b: Pick<GridRect, "x" | "y" | "w" | "h">,
): boolean {
  return (
    a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y
  );
}

/**
 * Vertically compacts panes into non-overlapping slots while preserving array
 * order so React keys & DOM ordering remain completely stable.
 */
export function compactGridVertically<T extends GridRect>(
  panes: T[],
  pinnedId?: string,
  opts?: GridBoundsOptions,
): T[] {
  const cols = opts?.cols ?? TERMINAL_GRID_COLS;
  const minW = opts?.minW ?? TERMINAL_MIN_PANE_W;
  const minH = opts?.minH ?? TERMINAL_MIN_PANE_H;
  const maxRows = opts?.maxRows ?? TERMINAL_MAX_GRID_ROWS;

  const placed: T[] = [];
  const ordered = [...panes].sort((a, b) => {
    if (a.instanceId === pinnedId) return -1;
    if (b.instanceId === pinnedId) return 1;
    return a.y - b.y || a.x - b.x;
  });

  for (const item of ordered) {
    const w = clampGridInt(item.w, minW, cols);
    const h = clampGridInt(item.h, minH, maxRows);
    const x = clampGridInt(item.x, 0, cols - w);
    let y = Math.max(0, Math.round(item.y));

    if (item.instanceId === pinnedId) {
      placed.push({ ...item, x, y, w, h });
      continue;
    }

    let guard = 0;
    while (guard < 80) {
      const hit = placed.find((p) => gridPanesOverlap({ x, y, w, h }, p));
      if (!hit) break;
      y = hit.y + hit.h;
      guard += 1;
    }

    while (y > 0) {
      const candidate = { x, y: y - 1, w, h };
      if (placed.some((p) => gridPanesOverlap(candidate, p))) break;
      y -= 1;
    }

    placed.push({ ...item, x, y, w, h });
  }

  const byId = new Map(placed.map((p) => [p.instanceId, p]));
  return panes.map((p) => byId.get(p.instanceId) ?? p);
}

export function findFreeGridSlot<T extends GridRect>(
  panes: T[],
  w: number,
  h: number,
  opts?: GridBoundsOptions,
): { x: number; y: number } {
  const cols = opts?.cols ?? TERMINAL_GRID_COLS;
  const minW = opts?.minW ?? TERMINAL_MIN_PANE_W;
  const minH = opts?.minH ?? TERMINAL_MIN_PANE_H;
  const maxRows = opts?.maxRows ?? TERMINAL_MAX_GRID_ROWS;

  const cw = clampGridInt(w, minW, cols);
  const ch = clampGridInt(h, minH, maxRows);
  const maxY = panes.reduce((m, p) => Math.max(m, p.y + p.h), 0);
  for (let y = 0; y <= maxY + 1; y++) {
    for (let x = 0; x <= cols - cw; x++) {
      if (!panes.some((p) => gridPanesOverlap({ x, y, w: cw, h: ch }, p))) {
        return { x, y };
      }
    }
  }
  return { x: 0, y: maxY };
}

/**
 * Moves a pane on the 24x24 grid or swaps slots atomically when dropped squarely
 * onto another pane without accidental tab nesting.
 */
export function moveGridPane<T extends GridRect>(
  panes: T[],
  instanceId: string,
  rawX: number,
  rawY: number,
  swapTargetId?: string,
  opts?: GridBoundsOptions,
): T[] {
  const cols = opts?.cols ?? TERMINAL_GRID_COLS;
  const active = panes.find((p) => p.instanceId === instanceId);
  if (!active) return panes;

  if (swapTargetId && swapTargetId !== instanceId) {
    const target = panes.find((p) => p.instanceId === swapTargetId);
    if (target) {
      const swapped = panes.map((p) => {
        if (p.instanceId === active.instanceId) {
          return { ...p, x: target.x, y: target.y, w: target.w, h: target.h };
        }
        if (p.instanceId === target.instanceId) {
          return { ...p, x: active.x, y: active.y, w: active.w, h: active.h };
        }
        return p;
      });
      return compactGridVertically(swapped, undefined, opts);
    }
  }

  const x = clampGridInt(rawX, 0, cols - active.w);
  const y = Math.max(0, Math.round(rawY));
  const moved = panes.map((p) =>
    p.instanceId === instanceId ? { ...p, x, y } : p,
  );
  return compactGridVertically(moved, instanceId, opts);
}

/**
 * Resizes a pane on the 24x24 grid with smooth edge coupling: dragging a shared
 * edge adjusts directly touching right/bottom neighbors whenever all touching
 * neighbors stay >= minW/minH.
 */
export function resizeGridPane<T extends GridRect>(
  panes: T[],
  instanceId: string,
  rawW: number,
  rawH: number,
  opts?: GridBoundsOptions,
): T[] {
  const cols = opts?.cols ?? TERMINAL_GRID_COLS;
  const minW = opts?.minW ?? TERMINAL_MIN_PANE_W;
  const minH = opts?.minH ?? TERMINAL_MIN_PANE_H;
  const maxRows = opts?.maxRows ?? TERMINAL_MAX_GRID_ROWS;

  const active = panes.find((p) => p.instanceId === instanceId);
  if (!active) return panes;

  const nextW = clampGridInt(rawW, minW, cols - active.x);
  const nextH = clampGridInt(rawH, minH, maxRows);
  const oldRight = active.x + active.w;
  const newRight = active.x + nextW;
  const oldBottom = active.y + active.h;
  const newBottom = active.y + nextH;

  let next = panes.map((p) =>
    p.instanceId === instanceId ? { ...p, w: nextW, h: nextH } : p,
  );

  if (newRight !== oldRight) {
    const rightNeighbors = next.filter(
      (p) =>
        p.instanceId !== instanceId &&
        p.x === oldRight &&
        p.y < Math.max(oldBottom, newBottom) &&
        p.y + p.h > active.y,
    );
    if (rightNeighbors.length > 0) {
      const dx = newRight - oldRight;
      const nbIds = new Set(rightNeighbors.map((nb) => nb.instanceId));
      const canAdjustAll = rightNeighbors.every(
        (nb) =>
          nb.w - dx >= minW &&
          nb.x + dx >= 0 &&
          !next.some(
            (other) =>
              other.instanceId !== instanceId &&
              !nbIds.has(other.instanceId) &&
              gridPanesOverlap(
                { x: nb.x + dx, y: nb.y, w: nb.w - dx, h: nb.h },
                other,
              ),
          ),
      );
      if (canAdjustAll) {
        next = next.map((p) =>
          nbIds.has(p.instanceId) ? { ...p, x: p.x + dx, w: p.w - dx } : p,
        );
      }
    }
  }

  if (newBottom !== oldBottom) {
    const bottomNeighbors = next.filter(
      (p) =>
        p.instanceId !== instanceId &&
        p.y === oldBottom &&
        p.x < Math.max(oldRight, newRight) &&
        p.x + p.w > active.x,
    );
    if (bottomNeighbors.length > 0) {
      const dy = newBottom - oldBottom;
      const nbIds = new Set(bottomNeighbors.map((nb) => nb.instanceId));
      const canAdjustAll = bottomNeighbors.every(
        (nb) =>
          nb.h - dy >= minH &&
          nb.y + dy >= 0 &&
          !next.some(
            (other) =>
              other.instanceId !== instanceId &&
              !nbIds.has(other.instanceId) &&
              gridPanesOverlap(
                { x: nb.x, y: nb.y + dy, w: nb.w, h: nb.h - dy },
                other,
              ),
          ),
      );
      if (canAdjustAll) {
        next = next.map((p) =>
          nbIds.has(p.instanceId) ? { ...p, y: p.y + dy, h: p.h - dy } : p,
        );
      }
    }
  }

  return compactGridVertically(next, instanceId, opts);
}

/**
 * Removes a pane and expands an adjacent equal-height horizontal sibling cleanly
 * to fill the vacated band before vertical compaction.
 */
export function removeGridPaneWithSiblingExpand<T extends GridRect>(
  panes: T[],
  instanceId: string,
  opts?: GridBoundsOptions,
): T[] {
  if (panes.length <= 1) return panes;
  const cols = opts?.cols ?? TERMINAL_GRID_COLS;
  const filtered = panes.filter((p) => p.instanceId !== instanceId);
  const removed = panes.find((p) => p.instanceId === instanceId);
  if (removed) {
    const leftSibling = filtered.find(
      (p) =>
        p.x + p.w === removed.x &&
        p.y === removed.y &&
        p.h === removed.h &&
        p.w + removed.w <= cols,
    );
    if (leftSibling) {
      return compactGridVertically(
        filtered.map((p) =>
          p.instanceId === leftSibling.instanceId
            ? { ...p, w: p.w + removed.w }
            : p,
        ),
        undefined,
        opts,
      );
    }
    const rightSibling = filtered.find(
      (p) =>
        p.x === removed.x + removed.w &&
        p.y === removed.y &&
        p.h === removed.h &&
        p.w + removed.w <= cols,
    );
    if (rightSibling) {
      return compactGridVertically(
        filtered.map((p) =>
          p.instanceId === rightSibling.instanceId
            ? { ...p, x: removed.x, w: p.w + removed.w }
            : p,
        ),
        undefined,
        opts,
      );
    }
  }
  return compactGridVertically(filtered, undefined, opts);
}
