import { beforeEach, describe, expect, it } from "vitest";
import { gridPanesOverlap } from "../../components/terminal/terminal-grid-math";
import {
  addMinePane,
  addMinePaneTab,
  buildClassicPanesForPreset,
  buildMineTemplatePanes,
  getMineCatalogEntry,
  getMinePaneTabs,
  isPureClassicPanes,
  loadMineTerminalState,
  MINE_PANE_CATALOG,
  MINE_TEMPLATES,
  MINE_TERMINAL_STORAGE_KEY,
  moveMinePane,
  removeMinePane,
  removeMinePaneTab,
  resizeMinePane,
  resolveMineActiveTab,
  sanitizeMinePanes,
  saveMineTerminalState,
  selectMinePaneTab,
} from "./mine-terminal-templates";

describe("Modular #mine terminal templates & 24x24 grid", () => {
  const memStore = new Map<string, string>();
  const mockStorage: Storage = {
    get length() {
      return memStore.size;
    },
    clear: () => memStore.clear(),
    getItem: (k: string) => memStore.get(k) ?? null,
    key: (idx: number) => Array.from(memStore.keys())[idx] ?? null,
    removeItem: (k: string) => {
      memStore.delete(k);
    },
    setItem: (k: string, v: string) => {
      memStore.set(k, String(v));
    },
  };

  beforeEach(() => {
    memStore.clear();
    Object.defineProperty(globalThis, "localStorage", {
      value: mockStorage,
      configurable: true,
      writable: true,
    });
  });

  it("ships 4 non-overlapping templates and layout-aware Classic presets", () => {
    expect(MINE_TEMPLATES.map((t) => t.id)).toEqual([
      "classic",
      "pro_depth",
      "staker_portfolio",
      "analytics",
    ]);

    for (const tpl of MINE_TEMPLATES) {
      const panes = buildMineTemplatePanes(tpl.id);
      expect(panes.length).toBeGreaterThanOrEqual(3);
      for (let i = 0; i < panes.length; i++) {
        const a = panes[i];
        expect(a.x).toBeGreaterThanOrEqual(0);
        expect(a.y).toBeGreaterThanOrEqual(0);
        expect(a.x + a.w).toBeLessThanOrEqual(24);
        for (let j = i + 1; j < panes.length; j++) {
          expect(gridPanesOverlap(a, panes[j])).toBe(false);
        }
      }
    }

    const flipped = buildClassicPanesForPreset("flipped");
    expect(flipped.find((p) => p.kind === "composer")?.x).toBe(0);
    expect(flipped.find((p) => p.kind === "chart")?.x).toBe(7);

    const pro = buildClassicPanesForPreset("pro");
    expect(pro.some((p) => p.kind === "depth")).toBe(true);
    expect(isPureClassicPanes(pro)).toBe(true);
  });

  it("adds, swaps, resizes, and removes panes cleanly without overlap", () => {
    let panes = buildMineTemplatePanes("classic");
    expect(isPureClassicPanes(panes)).toBe(true);

    panes = addMinePane(panes, "stake");
    expect(panes).toHaveLength(4);
    expect(isPureClassicPanes(panes)).toBe(false);

    const swapped = moveMinePane(
      panes,
      panes[0].instanceId,
      panes[2].x,
      panes[2].y,
      panes[2].instanceId,
    );
    expect(swapped[0].x).toBe(panes[2].x);

    const resized = resizeMinePane(
      buildMineTemplatePanes("classic"),
      "classic-chart-1",
      15,
      15,
    );
    for (let i = 0; i < resized.length; i++) {
      for (let j = i + 1; j < resized.length; j++) {
        expect(gridPanesOverlap(resized[i], resized[j])).toBe(false);
      }
    }

    const removed = removeMinePane(panes, panes[panes.length - 1].instanceId);
    expect(removed).toHaveLength(3);
    expect(removeMinePane([panes[0]], panes[0].instanceId)).toHaveLength(1);
  });

  it("supports manual tab stacking, switching, and closing", () => {
    let panes = buildMineTemplatePanes("classic");
    const targetId = panes[1].instanceId;

    panes = addMinePaneTab(panes, targetId, "portfolio");
    const stacked = panes.find((p) => p.instanceId === targetId)!;
    const tabs = getMinePaneTabs(stacked);
    expect(tabs).toHaveLength(2);
    expect(resolveMineActiveTab(stacked).kind).toBe("portfolio");
    expect(isPureClassicPanes(panes)).toBe(false);

    panes = selectMinePaneTab(panes, targetId, tabs[0].id);
    expect(
      resolveMineActiveTab(panes.find((p) => p.instanceId === targetId)!).kind,
    ).toBe("records");

    panes = removeMinePaneTab(panes, targetId, tabs[1].id);
    const unwrapped = panes.find((p) => p.instanceId === targetId)!;
    expect(unwrapped.tabs).toBeUndefined();
    expect(unwrapped.kind).toBe("records");
  });

  it("persists state and sanitizes invalid/corrupt localStorage payloads", () => {
    mockStorage.setItem(MINE_TERMINAL_STORAGE_KEY, "{bad");
    const fallback = loadMineTerminalState("default");
    expect(fallback.activeTemplateId).toBe("classic");
    expect(fallback.panesByTemplate.classic).toHaveLength(3);

    const customPanes = addMinePane(
      buildMineTemplatePanes("staker_portfolio"),
      "journal",
    );
    saveMineTerminalState({
      activeTemplateId: "staker_portfolio",
      panesByTemplate: {
        classic: buildMineTemplatePanes("classic"),
        staker_portfolio: customPanes,
      },
      customTemplates: [
        {
          id: "mine-custom-1",
          name: "My Miner",
          createdAt: 1700000000000,
          panes: customPanes,
        },
      ],
      classicCustomized: false,
    });

    const loaded = loadMineTerminalState("default");
    expect(loaded.activeTemplateId).toBe("staker_portfolio");
    expect(loaded.panesByTemplate.staker_portfolio).toHaveLength(5);
    expect(loaded.customTemplates[0].name).toBe("My Miner");

    for (const entry of MINE_PANE_CATALOG) {
      expect(getMineCatalogEntry(entry.kind).kind).toBe(entry.kind);
    }
    expect(sanitizeMinePanes([{ kind: "invalid" }])).toHaveLength(3);
  });
});
