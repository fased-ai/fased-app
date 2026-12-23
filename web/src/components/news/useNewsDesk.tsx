import type {
  CalendarViewMode,
  CalendarImpactFilter,
} from "./NewsCalendarView";
import type { TreemapColorMode } from "./MarketSentimentTreemap";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  ChevronDown,
  LayoutDashboard,
  Plus,
  SlidersHorizontal,
  X,
} from "../../icons";
import { TerminalTemplatesPopover } from "../terminal/TerminalTemplatesPopover";
import { startCoreMarketFeeds } from "../../market-data";
import { activateIntelPacks } from "../../news";
import {
  addPaneInstance,
  createCustomNewsTemplate,
  createWorkspaceFromTemplate,
  getPaneTabs,
  isNewsTradeBridgeKind,
  loadCustomNewsTemplates,
  loadDeskStore,
  NEWS_DESK_TEMPLATES,
  NEWS_PANE_CATALOG,
  NEWS_TOPIC_OPTIONS,
  readAutoPacksPref,
  saveCustomNewsTemplates,
  saveDeskStore,
  writeAutoPacksPref,
  type NewsDeskTemplate,
  type NewsDeskStore,
  type NewsDeskWorkspace,
  type NewsPaneInstance,
  type NewsPaneKind,
  type NewsTopicKey,
} from "./news-desk-templates";
import { PaneKindIcon } from "./NewsVisualAtoms";

import { useWorkspaceLayout } from "../../use-workspace-layout";
import {
  BENTO_STORAGE_KEY,
  CUSTOM_TEMPLATES_STORAGE_KEY,
} from "./news-desk-templates";
import type {
  NewsCommandTerminalProps,
  TerminalLens,
} from "./NewsCommandTerminal";
const LENS_ITEMS: ReadonlyArray<{ id: TerminalLens; label: string }> = [
  { id: "all", label: "All" },
  { id: "markets", label: "Markets" },
  { id: "crypto", label: "Crypto" },
  { id: "macro", label: "Macro" },
  { id: "commodities", label: "Commodities" },
  { id: "geo", label: "Geo" },
];

const ADD_PANE_GROUPS: ReadonlyArray<{
  id: "visuals" | "streams" | "markets" | "trading" | "automation";
  label: string;
}> = [
  { id: "visuals", label: "Visuals & Heatmaps" },
  { id: "streams", label: "News & Streams" },
  { id: "markets", label: "Markets & Intel" },
  { id: "trading", label: "Trading" },
  { id: "automation", label: "Automation" },
];

const defaults = {
  heatmapMode: "price" as TreemapColorMode,
  velocityView: "bars" as "bars" | "plot",
  calCompactView: "list" as CalendarViewMode,
  calCompactImpact: "all" as CalendarImpactFilter,
  screenerTab: "screener" as "screener" | "seasonality",
  wireQualityMode: "all" as "all" | "signal",
  seasonSymbol: "BTC" as "BTC" | "ETH" | "SOL",
};
type View = typeof defaults;
function useNewsPaneViews(desks: NewsDeskStore["desks"], deskId: string) {
  const [views, setViews] = useState<Record<string, View>>({});
  // Pane and tab IDs can be reused after removal. Retain every inactive tab
  // that still belongs to a saved desk and drop only detached drafts.
  useEffect(() => {
    setViews((previous) => {
      if (!Object.keys(previous).length) return previous;
      const keys = new Set<string>();
      for (const desk of Object.values(desks))
        for (const pane of desk.panes)
          for (const tab of getPaneTabs(pane)) {
            keys.add(
              JSON.stringify([desk.id, pane.instanceId, tab.tabId, tab.kind]),
            );
          }
      const retained = Object.entries(previous).filter(([key]) =>
        keys.has(key),
      );
      return retained.length === Object.keys(previous).length
        ? previous
        : Object.fromEntries(retained);
    });
  }, [desks]);
  return (pane: NewsPaneInstance) => {
    const key = JSON.stringify([
      deskId,
      pane.instanceId,
      pane.activeTabId ?? getPaneTabs(pane)[0].tabId,
      pane.kind,
    ]);
    function set<K extends keyof View>(field: K) {
      return (value: View[K]) =>
        setViews((prev) => ({
          ...prev,
          [key]: { ...(prev[key] ?? defaults), [field]: value },
        }));
    }
    return { key, ...(views[key] ?? defaults), set };
  };
}
export type NewsPaneView = ReturnType<ReturnType<typeof useNewsPaneViews>>;
export function useNewsDesk({
  core,
  t,
  onTopicChange,
  onFeedsActivated,
}: Pick<
  NewsCommandTerminalProps,
  "core" | "t" | "onTopicChange" | "onFeedsActivated"
>) {
  const [deskStore, updateStore] = useWorkspaceLayout(
    BENTO_STORAGE_KEY,
    loadDeskStore,
    saveDeskStore,
  );
  const [customTemplates, setCustomTemplates] = useWorkspaceLayout(
    CUSTOM_TEMPLATES_STORAGE_KEY,
    loadCustomNewsTemplates,
    saveCustomNewsTemplates,
  );
  const [autoEnableFeeds, setAutoEnableFeeds] = useState<boolean>(() =>
    readAutoPacksPref(),
  );
  const [packBanner, setPackBanner] = useState<{
    message: string;
    pendingPacks?: string[];
  } | null>(null);
  const [activatingPacks, setActivatingPacks] = useState(false);

  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [topicMenuOpen, setTopicMenuOpen] = useState(false);
  const [addPaneOpen, setAddPaneOpen] = useState(false);
  const [addPaneScope, setAddPaneScope] = useState<"desk" | "pinned">("desk");
  const [addPaneTopic, setAddPaneTopic] = useState<NewsTopicKey>("crypto");
  const templatesMenuRef = useRef<HTMLDivElement | null>(null);
  const topicMenuRef = useRef<HTMLDivElement | null>(null);
  const addPaneMenuRef = useRef<HTMLDivElement | null>(null);

  const [wlManualOverrides, setWlManualOverrides] = useState<
    Record<string, string>
  >({});
  const activeDesk: NewsDeskWorkspace = useMemo(() => {
    return (
      deskStore.desks[deskStore.activeDeskId] ??
      Object.values(deskStore.desks)[0] ??
      createWorkspaceFromTemplate("markets-command")
    );
  }, [deskStore]);

  const lens: NewsTopicKey = activeDesk.topic;

  const hasTradeBridgePane = useMemo(
    () =>
      activeDesk.panes.some((pane) =>
        getPaneTabs(pane).some((tb) => isNewsTradeBridgeKind(tb.kind)),
      ),
    [activeDesk.panes],
  );

  useEffect(() => {
    onTopicChange?.(activeDesk.topic);
  }, [activeDesk.topic, onTopicChange]);

  function updateActiveDesk(
    updater: (desk: NewsDeskWorkspace) => NewsDeskWorkspace,
  ) {
    updateStore((prev) => {
      const cur = prev.desks[prev.activeDeskId] ?? activeDesk;
      const updated = updater(cur);
      return {
        ...prev,
        desks: {
          ...prev.desks,
          [updated.id]: updated,
        },
      };
    });
  }

  function setDeskTopic(topic: NewsTopicKey) {
    setWlManualOverrides({});
    updateActiveDesk((d) => ({ ...d, topic }));
  }

  async function triggerPackActivation(packIds: string[]) {
    if (!packIds.length || core.mode !== "ready" || activatingPacks) return;
    setActivatingPacks(true);
    try {
      await startCoreMarketFeeds(core, { scope: "news" }).catch(() => {});
      const res = await activateIntelPacks(core, packIds, true);
      if (res.activated > 0) {
        setPackBanner({
          message: `${t("Activated")} ${res.activated} ${t("feeds")}`,
        });
        onFeedsActivated?.();
      } else {
        setPackBanner(null);
      }
    } catch {
      setPackBanner(null);
    } finally {
      setActivatingPacks(false);
    }
  }

  function selectDeskTemplate(templateId: string) {
    setTemplatesOpen(false);
    setWlManualOverrides({});
    const tpl =
      NEWS_DESK_TEMPLATES.find((item) => item.id === templateId) ??
      NEWS_DESK_TEMPLATES[0];
    updateStore((prev) => ({
      ...prev,
      activeDeskId: tpl.id,
      desks: prev.desks[tpl.id]
        ? prev.desks
        : { ...prev.desks, [tpl.id]: createWorkspaceFromTemplate(tpl.id) },
    }));
    if (tpl.autoPacks.length > 0) {
      if (autoEnableFeeds) {
        void triggerPackActivation(tpl.autoPacks);
      } else {
        setPackBanner({
          message: `${tpl.autoPacks.length} ${t("template packs")}`,
          pendingPacks: tpl.autoPacks,
        });
      }
    } else {
      setPackBanner(null);
    }
  }

  function resetActiveDesk() {
    const fresh = createWorkspaceFromTemplate(activeDesk.templateId);
    updateStore((prev) => ({
      ...prev,
      desks: {
        ...prev.desks,
        [activeDesk.id]: { ...fresh, id: activeDesk.id },
      },
    }));
    setTemplatesOpen(false);
  }

  function handleSaveCustomTemplate(name: string) {
    const created = createCustomNewsTemplate(name, activeDesk);
    setCustomTemplates((prev) => [created, ...prev].slice(0, 24));
  }

  function handleApplyCustomTemplate(tpl: NewsDeskTemplate) {
    setTemplatesOpen(false);
    setWlManualOverrides({});
    updateStore((prev) => ({
      ...prev,
      activeDeskId: tpl.id,
      desks: {
        ...prev.desks,
        [tpl.id]: {
          id: tpl.id,
          name: tpl.name,
          templateId: tpl.id,
          topic: tpl.topic,
          autoPacks: [...tpl.autoPacks],
          panes: tpl.panes.map((p, idx) => ({
            ...p,
            instanceId: `${tpl.id}-${p.kind}-${idx + 1}`,
          })),
        },
      },
    }));
  }

  function handleDeleteCustomTemplate(tplId: string) {
    setCustomTemplates((prev) => prev.filter((item) => item.id !== tplId));
  }

  function toggleAutoEnableFeeds() {
    writeAutoPacksPref(!autoEnableFeeds);
    setAutoEnableFeeds(!autoEnableFeeds);
  }

  function handleAddPane(kind: NewsPaneKind) {
    const overrides: Partial<Omit<NewsPaneInstance, "instanceId" | "kind">> =
      addPaneScope === "pinned"
        ? { scopeMode: "pinned", pinnedTopic: addPaneTopic }
        : { scopeMode: "desk" };
    updateActiveDesk((d) => ({
      ...d,
      panes: addPaneInstance(d.panes, kind, overrides),
    }));
    setAddPaneOpen(false);
  }

  useEffect(() => {
    if (!templatesOpen && !topicMenuOpen && !addPaneOpen) return;
    function onDocDown(e: MouseEvent) {
      const target = e.target as Node | null;
      if (templatesOpen && !templatesMenuRef.current?.contains(target)) {
        setTemplatesOpen(false);
      }
      if (topicMenuOpen && !topicMenuRef.current?.contains(target)) {
        setTopicMenuOpen(false);
      }
      if (addPaneOpen && !addPaneMenuRef.current?.contains(target)) {
        setAddPaneOpen(false);
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setTemplatesOpen(false);
        setTopicMenuOpen(false);
        setAddPaneOpen(false);
      }
    }
    window.addEventListener("mousedown", onDocDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDocDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [templatesOpen, topicMenuOpen, addPaneOpen]);

  const activeLensLabel =
    LENS_ITEMS.find((it) => it.id === lens)?.label ?? "All";

  const rightToolbarContent = (
    <>
      {packBanner && (
        <div className="nws-pack-banner f-mono" data-testid="desk-pack-banner">
          <span>{packBanner.message}</span>
          {packBanner.pendingPacks && (
            <button
              type="button"
              className="nws-cmd-reset-link"
              disabled={activatingPacks}
              onClick={() =>
                void triggerPackActivation(packBanner.pendingPacks!)
              }
            >
              {t("Enable")}
            </button>
          )}
          <button
            type="button"
            className="nws-bento-act-btn"
            aria-label={t("Close")}
            onClick={() => setPackBanner(null)}
          >
            <X size={10} aria-hidden="true" />
          </button>
        </div>
      )}

      <div ref={templatesMenuRef} className="nws-cmd-panel-menu-wrap">
        <button
          type="button"
          className={`f-icon-btn ${templatesOpen ? "is-active" : ""}`}
          data-testid="terminal-templates-btn"
          title={`${t("Templates")}: ${t(activeDesk.name)}`}
          aria-label={`${t("Templates")}: ${t(activeDesk.name)}`}
          aria-expanded={templatesOpen}
          onClick={() => {
            setTemplatesOpen((v) => !v);
            setTopicMenuOpen(false);
            setAddPaneOpen(false);
          }}
        >
          <LayoutDashboard size={14} aria-hidden="true" />
        </button>
        {templatesOpen && (
          <TerminalTemplatesPopover
            t={t}
            menuTestId="terminal-templates-modal"
            resetTestId="terminal-reset-desk-btn"
            customListTestId="news-custom-templates-list"
            saveBtnTestId="news-save-template-btn"
            saveInputTestId="news-save-template-input"
            saveSubmitTestId="news-save-template-submit"
            defaultCustomName={`${t(activeDesk.name)} Custom`}
            builtIn={NEWS_DESK_TEMPLATES.map((tpl) => ({
              id: tpl.id,
              label: t(tpl.name),
              description: `${tpl.panes.length} ${t("panes")}${tpl.autoPacks.length > 0 ? ` · ${tpl.autoPacks.length} ${t("packs")}` : ""}`,
              active: activeDesk.templateId === tpl.id,
              testId: `template-card-${tpl.id}`,
            }))}
            customTemplates={customTemplates.map((tpl) => ({
              id: tpl.id,
              name: tpl.name,
              meta: `${tpl.panes.length} ${t("panes")}`,
              testId: `news-custom-template-${tpl.id}`,
              deleteTestId: `news-delete-template-${tpl.id}`,
            }))}
            onSelectBuiltIn={(id) => selectDeskTemplate(id)}
            onResetLayout={() => {
              resetActiveDesk();
              setTemplatesOpen(false);
            }}
            onApplyCustomTemplate={(id) => {
              const found = customTemplates.find((tpl) => tpl.id === id);
              if (found) handleApplyCustomTemplate(found);
            }}
            onDeleteCustomTemplate={(id) => handleDeleteCustomTemplate(id)}
            onSaveCustomTemplate={(name) => handleSaveCustomTemplate(name)}
            footer={
              <label className="nws-tpl-auto-row">
                <input
                  type="checkbox"
                  data-testid="terminal-auto-packs-toggle"
                  checked={autoEnableFeeds}
                  onChange={toggleAutoEnableFeeds}
                />
                <span>{t("Auto-enable matching feeds")}</span>
              </label>
            }
          />
        )}
      </div>

      <div ref={addPaneMenuRef} className="nws-cmd-panel-menu-wrap">
        <button
          type="button"
          className={`f-icon-btn ${addPaneOpen ? "is-active" : ""}`}
          data-testid="terminal-add-pane-btn"
          title={t("Add Pane")}
          aria-label={t("Add Pane")}
          aria-expanded={addPaneOpen}
          onClick={() => {
            setAddPaneOpen((v) => !v);
            setTemplatesOpen(false);
            setTopicMenuOpen(false);
          }}
        >
          <Plus size={14} aria-hidden="true" />
        </button>
        {addPaneOpen && (
          <div
            className="nws-add-pane-drawer"
            data-testid="terminal-add-pane-drawer"
          >
            <div className="nws-cmd-pop-head">
              <strong>{t("Add Pane")}</strong>
              <div className="nws-reader-view-seg" role="group">
                <button
                  type="button"
                  aria-pressed={addPaneScope === "desk"}
                  className={addPaneScope === "desk" ? "is-active" : ""}
                  onClick={() => setAddPaneScope("desk")}
                >
                  {t("Follow Desk")}
                </button>
                <button
                  type="button"
                  aria-pressed={addPaneScope === "pinned"}
                  className={addPaneScope === "pinned" ? "is-active" : ""}
                  onClick={() => setAddPaneScope("pinned")}
                >
                  {t("Pin Filter")}
                </button>
              </div>
            </div>
            {addPaneScope === "pinned" && (
              <div className="nws-bento-pop-pills">
                {NEWS_TOPIC_OPTIONS.map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    className={`nws-cat-pill ${addPaneTopic === opt.id ? "is-active" : ""}`}
                    onClick={() => setAddPaneTopic(opt.id)}
                  >
                    {t(opt.label)}
                  </button>
                ))}
              </div>
            )}
            <div className="nws-add-pane-groups">
              {ADD_PANE_GROUPS.map((grp) => (
                <div key={grp.id} className="nws-add-pane-grp">
                  <span className="nws-bento-pop-lbl">{t(grp.label)}</span>
                  <div className="nws-add-pane-grid">
                    {NEWS_PANE_CATALOG.filter((e) => e.group === grp.id).map(
                      (entry) => (
                        <button
                          key={entry.kind}
                          type="button"
                          data-testid={`add-pane-kind-${entry.kind}`}
                          className="nws-add-pane-item"
                          onClick={() => handleAddPane(entry.kind)}
                        >
                          <PaneKindIcon kind={entry.kind} size={12} />
                          <span>{t(entry.label)}</span>
                        </button>
                      ),
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>

      <div ref={topicMenuRef} className="nws-subbar-dd-wrap">
        <button
          type="button"
          className={`wt-btn-soft nws-subbar-dd-btn ${topicMenuOpen ? "is-active" : ""}`}
          data-testid="terminal-topic-btn"
          aria-haspopup="menu"
          aria-expanded={topicMenuOpen}
          title={`${t("Filter")}: ${t(activeLensLabel)}`}
          onClick={() => {
            setTopicMenuOpen((v) => !v);
            setTemplatesOpen(false);
            setAddPaneOpen(false);
          }}
        >
          <SlidersHorizontal size={11} aria-hidden="true" />
          <span>{t(activeLensLabel)}</span>
          <ChevronDown size={10} aria-hidden="true" />
        </button>
        {topicMenuOpen && (
          <div
            className="nws-subbar-dd-pop is-align-right"
            data-testid="terminal-topic-menu"
            role="menu"
          >
            {LENS_ITEMS.map((item) => {
              const active = lens === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="menuitemradio"
                  aria-checked={active}
                  data-testid={`terminal-lens-${item.id}`}
                  className={`nws-subbar-dd-item ${active ? "is-active" : ""}`}
                  onClick={() => {
                    setDeskTopic(item.id);
                    setTopicMenuOpen(false);
                  }}
                >
                  <span>{t(item.label)}</span>
                  {active && <Check size={11} aria-hidden="true" />}
                </button>
              );
            })}
          </div>
        )}
      </div>
    </>
  );

  const viewFor = useNewsPaneViews(deskStore.desks, activeDesk.id);
  return {
    viewFor,
    activeDesk,
    updateActiveDesk,
    lens,
    hasTradeBridgePane,
    rightToolbarContent,
    wlManualOverrides,
    setWlManualOverrides,
  };
}
