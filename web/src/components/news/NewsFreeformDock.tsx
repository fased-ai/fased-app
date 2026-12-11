import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  type ReactNode,
} from "react";
import {
  DockviewReact,
  type DockviewApi,
  type DockviewReadyEvent,
  type DockviewTheme,
  type IDockviewPanelProps,
  type SerializedDockview,
} from "dockview-react";
import "dockview-react/dist/styles/dockview.css";
import "../trade/TradeFreeformDock.css";

export type NewsDockPaneId =
  | "heatmap"
  | "matrix"
  | "scatter"
  | "map"
  | "wire"
  | "story"
  | "watchlist"
  | "predictions"
  | "livetv"
  | "pulse"
  | "calendar"
  | "screener"
  | "workflows";

export const NEWS_FREEFORM_LAYOUT_KEY = "fased.news.freeform.layout.v2";

const FASED_DOCKVIEW_THEME: DockviewTheme = {
  name: "fased",
  className: "dockview-theme-fased",
};

const EMPTY_PANES: Record<NewsDockPaneId, ReactNode> = {
  heatmap: null,
  matrix: null,
  scatter: null,
  map: null,
  wire: null,
  story: null,
  watchlist: null,
  predictions: null,
  livetv: null,
  pulse: null,
  calendar: null,
  screener: null,
  workflows: null,
};

const NewsDockPaneContext =
  createContext<Record<NewsDockPaneId, ReactNode>>(EMPTY_PANES);

function makeNewsDockPanel(id: NewsDockPaneId) {
  return function NewsStaticDockPanel(_props: IDockviewPanelProps) {
    const panes = useContext(NewsDockPaneContext);
    return <div className="nws-ff-pane-body">{panes[id]}</div>;
  };
}

const NEWS_PANEL_COMPONENTS: Record<
  NewsDockPaneId,
  React.FunctionComponent<IDockviewPanelProps>
> = {
  heatmap: makeNewsDockPanel("heatmap"),
  matrix: makeNewsDockPanel("matrix"),
  scatter: makeNewsDockPanel("scatter"),
  map: makeNewsDockPanel("map"),
  wire: makeNewsDockPanel("wire"),
  story: makeNewsDockPanel("story"),
  watchlist: makeNewsDockPanel("watchlist"),
  predictions: makeNewsDockPanel("predictions"),
  livetv: makeNewsDockPanel("livetv"),
  pulse: makeNewsDockPanel("pulse"),
  calendar: makeNewsDockPanel("calendar"),
  screener: makeNewsDockPanel("screener"),
  workflows: makeNewsDockPanel("workflows"),
};

function buildDefaultNewsDockLayout(
  api: DockviewApi,
  titles: Record<NewsDockPaneId, string>,
  isCompact: boolean,
) {
  if (isCompact) {
    api.addPanel({ id: "wire", component: "wire", title: titles.wire });
    for (const id of [
      "heatmap",
      "matrix",
      "scatter",
      "map",
      "story",
      "watchlist",
      "predictions",
      "livetv",
      "pulse",
      "calendar",
      "screener",
      "workflows",
    ] as const) {
      api.addPanel({
        id,
        component: id,
        title: titles[id],
        position: { referencePanel: "wire", direction: "within" },
      });
    }
    api.getPanel("wire")?.api.setActive();
    return;
  }

  // Build 3 balanced full-height columns first, then split each column vertically.
  api.addPanel({ id: "heatmap", component: "heatmap", title: titles.heatmap });
  api.addPanel({
    id: "matrix",
    component: "matrix",
    title: titles.matrix,
    position: { referencePanel: "heatmap", direction: "within" },
  });
  api.addPanel({
    id: "scatter",
    component: "scatter",
    title: titles.scatter,
    position: { referencePanel: "heatmap", direction: "within" },
  });
  api.addPanel({
    id: "map",
    component: "map",
    title: titles.map,
    position: { referencePanel: "heatmap", direction: "within" },
  });
  api.addPanel({
    id: "wire",
    component: "wire",
    title: titles.wire,
    position: { referencePanel: "heatmap", direction: "right" },
  });
  api.addPanel({
    id: "predictions",
    component: "predictions",
    title: titles.predictions,
    position: { referencePanel: "wire", direction: "right" },
  });

  // Left column bottom: Tradable Watchlist / Screener & Seasonality
  api.addPanel({
    id: "watchlist",
    component: "watchlist",
    title: titles.watchlist,
    position: { referencePanel: "heatmap", direction: "below" },
  });
  api.addPanel({
    id: "screener",
    component: "screener",
    title: titles.screener,
    position: { referencePanel: "watchlist", direction: "within" },
  });

  // Center column bottom: Story Card / 4D Pulse & Risk
  api.addPanel({
    id: "story",
    component: "story",
    title: titles.story,
    position: { referencePanel: "wire", direction: "below" },
  });
  api.addPanel({
    id: "pulse",
    component: "pulse",
    title: titles.pulse,
    position: { referencePanel: "story", direction: "within" },
  });

  // Right column top tabs + bottom Global Live TV
  api.addPanel({
    id: "calendar",
    component: "calendar",
    title: titles.calendar,
    position: { referencePanel: "predictions", direction: "within" },
  });
  api.addPanel({
    id: "workflows",
    component: "workflows",
    title: titles.workflows,
    position: { referencePanel: "predictions", direction: "within" },
  });
  api.addPanel({
    id: "livetv",
    component: "livetv",
    title: titles.livetv,
    position: { referencePanel: "predictions", direction: "below" },
  });

  api.getPanel("heatmap")?.api.setActive();
  api.getPanel("wire")?.api.setActive();
  api.getPanel("story")?.api.setActive();
  api.getPanel("watchlist")?.api.setActive();
  api.getPanel("predictions")?.api.setActive();
}

function readSavedDockLayout(): SerializedDockview | null {
  try {
    const raw = localStorage.getItem(NEWS_FREEFORM_LAYOUT_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as SerializedDockview;
    if (parsed && typeof parsed === "object" && "grid" in parsed) {
      return parsed;
    }
  } catch {}
  return null;
}

export interface NewsFreeformDockProps {
  panes: Record<NewsDockPaneId, ReactNode>;
  titles: Record<NewsDockPaneId, string>;
  resetNonce: number;
}

export function NewsFreeformDock({
  panes,
  titles,
  resetNonce,
}: NewsFreeformDockProps) {
  const apiRef = useRef<DockviewApi | null>(null);
  const titlesRef = useRef(titles);
  titlesRef.current = titles;
  const lastResetRef = useRef(resetNonce);

  const paneValue = useMemo(() => panes, [panes]);

  useEffect(() => {
    const api = apiRef.current;
    if (!api) return;
    for (const id of Object.keys(titles) as NewsDockPaneId[]) {
      const p = api.getPanel(id);
      if (p && p.title !== titles[id]) {
        p.api.setTitle(titles[id]);
      }
    }
  }, [titles]);

  useEffect(() => {
    if (resetNonce === lastResetRef.current) return;
    lastResetRef.current = resetNonce;
    const api = apiRef.current;
    if (!api) return;
    try {
      localStorage.removeItem(NEWS_FREEFORM_LAYOUT_KEY);
    } catch {}
    api.clear();
    const isCompact =
      typeof window !== "undefined" ? window.innerWidth < 920 : false;
    buildDefaultNewsDockLayout(api, titlesRef.current, isCompact);
  }, [resetNonce]);

  function handleReady(event: DockviewReadyEvent) {
    const api = event.api;
    apiRef.current = api;
    const isCompact =
      typeof window !== "undefined" ? window.innerWidth < 920 : false;
    const saved = !isCompact ? readSavedDockLayout() : null;
    if (saved) {
      try {
        api.fromJSON(saved);
      } catch {
        api.clear();
        buildDefaultNewsDockLayout(api, titlesRef.current, isCompact);
      }
    } else {
      buildDefaultNewsDockLayout(api, titlesRef.current, isCompact);
    }

    api.onDidLayoutChange(() => {
      if (typeof window !== "undefined" && window.innerWidth < 920) return;
      try {
        localStorage.setItem(
          NEWS_FREEFORM_LAYOUT_KEY,
          JSON.stringify(api.toJSON()),
        );
      } catch {}
    });
  }

  return (
    <NewsDockPaneContext.Provider value={paneValue}>
      <div className="nws-ff-dock-host" data-testid="news-freeform-dock">
        <DockviewReact
          theme={FASED_DOCKVIEW_THEME}
          components={NEWS_PANEL_COMPONENTS}
          onReady={handleReady}
        />
      </div>
    </NewsDockPaneContext.Provider>
  );
}

export default NewsFreeformDock;
