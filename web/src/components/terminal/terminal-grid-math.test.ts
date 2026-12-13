import { describe, expect, it } from "vitest";
import {
  compactGridVertically,
  findFreeGridSlot,
  gridPanesOverlap,
  moveGridPane,
  removeGridPaneWithSiblingExpand,
  resizeGridPane,
  type GridRect,
} from "./terminal-grid-math";

describe("terminal-grid-math (shared 24x24 fluid terminal engine)", () => {
  it("detects overlap accurately and compacts vertically without losing array order", () => {
    const a: GridRect = { instanceId: "a", x: 0, y: 4, w: 12, h: 8 };
    const b: GridRect = { instanceId: "b", x: 12, y: 10, w: 12, h: 8 };
    const c: GridRect = { instanceId: "c", x: 0, y: 6, w: 12, h: 6 };
    expect(gridPanesOverlap(a, c)).toBe(true);
    expect(gridPanesOverlap(a, b)).toBe(false);

    const compacted = compactGridVertically([a, b, c]);
    expect(compacted.map((p) => p.instanceId)).toEqual(["a", "b", "c"]);
    expect(compacted[0]).toMatchObject({ x: 0, y: 0, w: 12, h: 8 });
    expect(compacted[1]).toMatchObject({ x: 12, y: 0, w: 12, h: 8 });
    expect(compacted[2]).toMatchObject({ x: 0, y: 8, w: 12, h: 6 });
  });

  it("swaps pane slots atomically on center drop without overlap", () => {
    const panes: GridRect[] = [
      { instanceId: "left", x: 0, y: 0, w: 16, h: 16 },
      { instanceId: "right", x: 16, y: 0, w: 8, h: 24 },
      { instanceId: "bottom", x: 0, y: 16, w: 16, h: 8 },
    ];
    const swapped = moveGridPane(panes, "left", 18, 2, "right");
    const byId = new Map(swapped.map((p) => [p.instanceId, p]));
    expect(byId.get("left")).toMatchObject({ x: 16, y: 0, w: 8, h: 24 });
    expect(byId.get("right")).toMatchObject({ x: 0, y: 0, w: 16, h: 16 });
    expect(byId.get("bottom")).toMatchObject({ x: 0, y: 16, w: 16, h: 8 });
  });

  it("couples shared horizontal and vertical edges smoothly on resize without pushing siblings off-screen", () => {
    // Vertical coupling between stacked Chart + Positions beside full-height Ticket
    const panes: GridRect[] = [
      { instanceId: "chart", x: 0, y: 0, w: 18, h: 16 },
      { instanceId: "pos", x: 0, y: 16, w: 18, h: 8 },
      { instanceId: "ticket", x: 18, y: 0, w: 6, h: 24 },
    ];
    const vertical = resizeGridPane(panes, "chart", 18, 14, {
      minW: 4,
      minH: 5,
    });
    const byIdV = new Map(vertical.map((p) => [p.instanceId, p]));
    expect(byIdV.get("chart")).toMatchObject({ x: 0, y: 0, w: 18, h: 14 });
    expect(byIdV.get("pos")).toMatchObject({ x: 0, y: 14, w: 18, h: 10 });
    expect(byIdV.get("ticket")).toMatchObject({ x: 18, y: 0, w: 6, h: 24 });

    // Horizontal coupling between two equal-height columns
    const cols: GridRect[] = [
      { instanceId: "left", x: 0, y: 0, w: 16, h: 24 },
      { instanceId: "right", x: 16, y: 0, w: 8, h: 24 },
    ];
    const horiz = resizeGridPane(cols, "left", 14, 24, { minW: 4, minH: 5 });
    const byIdH = new Map(horiz.map((p) => [p.instanceId, p]));
    expect(byIdH.get("left")).toMatchObject({ x: 0, y: 0, w: 14, h: 24 });
    expect(byIdH.get("right")).toMatchObject({ x: 14, y: 0, w: 10, h: 24 });
  });

  it("expands adjacent equal-height horizontal sibling on pane removal and finds free slots", () => {
    const panes: GridRect[] = [
      { instanceId: "a", x: 0, y: 0, w: 12, h: 12 },
      { instanceId: "b", x: 12, y: 0, w: 12, h: 12 },
    ];
    const next = removeGridPaneWithSiblingExpand(panes, "b");
    expect(next).toHaveLength(1);
    expect(next[0]).toMatchObject({
      instanceId: "a",
      x: 0,
      y: 0,
      w: 24,
      h: 12,
    });

    const slot = findFreeGridSlot(next, 12, 8);
    expect(slot).toEqual({ x: 0, y: 12 });
  });
});
