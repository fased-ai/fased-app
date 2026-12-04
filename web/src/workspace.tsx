import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { defaultSetup, type Provider, type SetupSettings } from "./state";
import { useCore } from "./core";
import { AIConnectionProvider } from "./ai-connection";
import { useAgentProfilesV2 } from "./agents/useAgentProfilesV2";
import {
  listNotifications,
  markNotificationsRead,
  type NotificationItem,
} from "./automation";
import { FasedStreamClient } from "./stream-store";
import {
  dispatchOSNotification,
  getOSNotificationsEnabled,
  OS_NOTIFY_PREF_EVENT,
} from "./os-notifications";
type WorkspaceAction =
  | { type: "setup"; patch: Partial<SetupSettings> }
  | { type: "profile"; id: string };
export type ProvidersPreset = {
  provider?: string;
  method?: "api-key" | "sign-in" | "local";
};
export type AppUpdateSummary = {
  available: boolean;
  latestVersion: string;
};
export type SettingsTab =
  | "general"
  | "providers"
  | "agents"
  | "data"
  | "cloud"
  | "notifications"
  | "instance"
  | "updates"
  | "diagnostics";

export function settingsTabFromHash(rawHash: string): SettingsTab | null {
  const clean = rawHash.replace(/^#/, "").split("?")[0] ?? "";
  switch (clean) {
    case "settings":
    case "settings/general":
      return "general";
    case "settings/providers":
    case "providers":
      return "providers";
    case "settings/agents":
    case "agents/settings":
    case "agents":
      return "agents";
    case "settings/data":
      return "data";
    case "settings/cloud":
    case "settings/api":
      return "cloud";
    case "settings/notifications":
      return "notifications";
    case "settings/instance":
    case "settings/connection":
      return "instance";
    case "settings/updates":
      return "updates";
    case "settings/diagnostics":
    case "settings/system":
      return "diagnostics";
    default:
      return null;
  }
}
export type PendingChatPrompt = {
  id: string;
  profileId: string;
  title?: string;
  prompt: string;
  draftOnly?: boolean;
};
export type PendingChatThread = {
  id: string;
  profileId: string;
  threadId: string;
};
export type AgentSettingsDraft = {
  values: {
    name: string;
    persona: string;
    provider: Provider;
    model: string;
    accountRef: string;
  };
  revision: number;
  baseline: string;
};
export type ChatModelDraft = { connectionRef: string; model: string };
const fallbackProfiles = [
  {
    id: "wen",
    name: "WEN Operator",
    role: "Mining research & allocation",
    initials: "WO",
    color: "lime",
    provider: "none" as Provider,
  },
];
function getRoute() {
  const rawHash = window.location.hash.slice(1);
  const raw = rawHash.split("?")[0] ?? "";
  if (!raw || settingsTabFromHash(raw) !== null) return "overview";
  const aliases: Record<string, string> = {
    dashboard: "overview",
    "agents/chat": "chat",
    "agents/review": "chat",
    intel: "news",
    "agents/news": "news",
    memory: "chat",
    "agents/memory": "chat",
    "agents/bots": "tasks",
    "agents/tasks": "tasks",
    terminals: "trade",
    "terminals/jupiter": "trade",
    "terminals/hyperliquid": "trade",
    mine: "mine",
    mining: "mine",
    "mine/discover": "mine",
    onchain: "trade",
    hyperliquid: "trade",
    charts: "trade",
    markets: "trade",
    worldmap: "news",
    predictions: "news",
    lab: "trade/strategies",
    "lab/scripts": "trade/strategies",
    "lab/desk": "trade/desk",
    "lab/journal": "trade/journal",
    strategies: "trade/strategies",
    pools: "trade/pools",
    defi: "trade/pools",
    quantlab: "trade/strategies",
    desk: "trade/desk",
    hub: "overview",
    swarm: "overview",
    network: "overview",
    activity: "overview",
  };
  const route = aliases[raw] ?? raw;
  if (
    route === "terminals/satcoin" ||
    route === "terminals/asset" ||
    route === "terminals/loss"
  )
    return "mine";
  if (route === "wallets") return "wallets/overview";
  return /^(overview|mine(\/(assets|strategies|portfolio|stake))?|trade(\/(strategies|pools|desk|journal))?|tasks|news|chat|wallets\/(overview|accounts|permissions|security|activity))$/.test(
    route,
  )
    ? route
    : "overview";
}
type WorkspaceDraftsValue = {
  chatDrafts: Map<string, string>;
  setChatDrafts: React.Dispatch<React.SetStateAction<Map<string, string>>>;
  chatModelDrafts: Map<string, ChatModelDraft>;
  setChatModelDrafts: React.Dispatch<
    React.SetStateAction<Map<string, ChatModelDraft>>
  >;
  agentSettingsDrafts: Map<string, AgentSettingsDraft>;
  setAgentSettingsDrafts: React.Dispatch<
    React.SetStateAction<Map<string, AgentSettingsDraft>>
  >;
};
type WorkspaceToastActions = {
  setToast: React.Dispatch<React.SetStateAction<string>>;
  notify: (title: string, detail?: string) => void;
};
const WorkspaceDraftsContext = createContext<WorkspaceDraftsValue | null>(null);
const WorkspaceToastActionsContext =
  createContext<WorkspaceToastActions | null>(null);
const WorkspaceToastValueContext = createContext<string | null>(null);

function WorkspaceDraftsProvider({ children }: { children: ReactNode }) {
  const [chatDrafts, setChatDrafts] = useState(new Map<string, string>());
  const [chatModelDrafts, setChatModelDrafts] = useState(
    new Map<string, ChatModelDraft>(),
  );
  const [agentSettingsDrafts, setAgentSettingsDrafts] = useState(
    new Map<string, AgentSettingsDraft>(),
  );
  const value = useMemo(
    () => ({
      chatDrafts,
      setChatDrafts,
      chatModelDrafts,
      setChatModelDrafts,
      agentSettingsDrafts,
      setAgentSettingsDrafts,
    }),
    [chatDrafts, chatModelDrafts, agentSettingsDrafts],
  );
  return (
    <WorkspaceDraftsContext.Provider value={value}>
      {children}
    </WorkspaceDraftsContext.Provider>
  );
}

function WorkspaceToastProvider({ children }: { children: ReactNode }) {
  const [toast, setToast] = useState("");
  useEffect(() => {
    if (!toast) return;
    const id = setTimeout(() => setToast(""), 4500);
    return () => clearTimeout(id);
  }, [toast]);
  const notify = useCallback((title: string, _detail?: string) => {
    setToast(title);
  }, []);
  const actions = useMemo(() => ({ setToast, notify }), [notify]);
  return (
    <WorkspaceToastActionsContext.Provider value={actions}>
      <WorkspaceToastValueContext.Provider value={toast}>
        {children}
      </WorkspaceToastValueContext.Provider>
    </WorkspaceToastActionsContext.Provider>
  );
}

export function useWorkspaceDrafts() {
  const value = useContext(WorkspaceDraftsContext);
  if (!value) throw new Error("Workspace drafts provider is missing");
  return value;
}

export function useWorkspaceToast() {
  const actions = useContext(WorkspaceToastActionsContext);
  const toast = useContext(WorkspaceToastValueContext);
  if (!actions || toast === null)
    throw new Error("Workspace toast provider is missing");
  return useMemo(() => ({ toast, ...actions }), [toast, actions]);
}

function useWorkspaceState() {
  const core = useCore();
  const toastActions = useContext(WorkspaceToastActionsContext);
  if (!toastActions) throw new Error("Workspace toast provider is missing");
  const { setToast, notify } = toastActions;
  const streamClientRef = useRef<FasedStreamClient | null>(null);
  if (!streamClientRef.current) {
    streamClientRef.current = new FasedStreamClient();
  }
  useEffect(() => {
    return () => {
      streamClientRef.current?.dispose();
      streamClientRef.current = null;
    };
  }, []);
  useEffect(() => {
    streamClientRef.current?.setCore({
      mode: core.mode,
      request: core.request,
      streamGet: core.streamGet,
    });
  }, [core.mode, core.request, core.streamGet]);
  const [osNotifyEnabled, setOsNotifyEnabled] = useState<boolean>(() =>
    getOSNotificationsEnabled(),
  );
  useEffect(() => {
    const syncPref = () => setOsNotifyEnabled(getOSNotificationsEnabled());
    window.addEventListener(OS_NOTIFY_PREF_EVENT, syncPref);
    window.addEventListener("storage", syncPref);
    return () => {
      window.removeEventListener(OS_NOTIFY_PREF_EVENT, syncPref);
      window.removeEventListener("storage", syncPref);
    };
  }, []);
  useEffect(() => {
    if (core.mode !== "ready" || !osNotifyEnabled || !streamClientRef.current)
      return;
    return streamClientRef.current.subscribe("automation", (msg) => {
      const payload = msg.payload as
        | {
            type?: string;
            notification?: { id?: string; title?: string; body?: string };
          }
        | undefined;
      const ntf = payload?.notification;
      if (ntf?.title) {
        dispatchOSNotification(ntf.id ?? "", ntf.title, ntf.body);
      }
    });
  }, [core.mode, osNotifyEnabled]);
  const agents = useAgentProfilesV2(core);
  const state = useMemo(() => {
    const profiles =
      agents.profiles.length > 0
        ? agents.profiles.map((p) => ({
            id: p.id,
            name: p.name,
            role: p.persona,
            initials: p.name
              .split(" ")
              .map((x) => x[0])
              .join("")
              .slice(0, 2),
            color: "lime",
            provider: p.provider as Provider,
          }))
        : fallbackProfiles;
    return {
      setup: core.setup?.settings ?? defaultSetup,
      profiles,
      selectedProfile: agents.profileId || profiles[0].id,
    };
  }, [core.setup, agents.profiles, agents.profileId]);
  const agentsActionRef = useRef({
    select: agents.select,
  });
  agentsActionRef.current = {
    select: agents.select,
  };
  const dispatch = useCallback(
    (action: WorkspaceAction) => {
      if (action.type === "profile") {
        void agentsActionRef.current.select(action.id);
        return;
      }
      void core.updateSetup(action.patch);
    },
    [core.updateSetup],
  );
  const [route, setRoute] = useState(getRoute);
  const routeRef = useRef(route);
  routeRef.current = route;
  const [appUpdate, setAppUpdate] = useState<AppUpdateSummary>({
    available: false,
    latestVersion: "",
  });
  useEffect(() => {
    let active = true;
    if (core.mode !== "ready") {
      setAppUpdate({ available: false, latestVersion: "" });
      return;
    }
    const check = () => {
      void core
        .request<{ available?: boolean; latestVersion?: string }>(
          "updates/summary",
        )
        .then((res) => {
          if (!active || !res) return;
          setAppUpdate({
            available: Boolean(res.available),
            latestVersion:
              typeof res.latestVersion === "string" ? res.latestVersion : "",
          });
        })
        .catch(() => {
          // Non-fatal: keep last known status without surfacing noise.
        });
    };
    check();
    const timer = window.setInterval(
      () => {
        if (document.visibilityState === "visible") check();
      },
      30 * 60 * 1000,
    );
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [core.mode, core.instanceId, core.request]);
  const [setupOpen, setSetupOpen] = useState(false);
  const [settingsModalTab, setSettingsModalTab] = useState<SettingsTab | null>(
    () => settingsTabFromHash(window.location.hash),
  );
  const openSettingsModal = useCallback((tab: SettingsTab = "general") => {
    setSettingsModalTab(tab);
  }, []);
  const closeSettingsModal = useCallback(() => {
    setSettingsModalTab(null);
    if (settingsTabFromHash(window.location.hash) !== null) {
      window.history.replaceState(
        window.history.state,
        "",
        `#${routeRef.current}`,
      );
    }
  }, []);
  const providersOpen = settingsModalTab === "providers";
  const [providersPreset, setProvidersPreset] =
    useState<ProvidersPreset | null>(null);
  const navigate = useCallback((path: string) => {
    const modalTab = settingsTabFromHash(path);
    if (modalTab) {
      setSettingsModalTab(modalTab);
      return;
    }
    setSettingsModalTab(null);
    window.location.hash = path;
  }, []);
  const setProvidersOpen = useCallback(
    (open: boolean) => {
      if (open) {
        openSettingsModal("providers");
      } else {
        closeSettingsModal();
      }
    },
    [openSettingsModal, closeSettingsModal],
  );
  const openProvidersWith = useCallback(
    (preset?: ProvidersPreset) => {
      setProvidersPreset(preset ?? null);
      openSettingsModal("providers");
    },
    [openSettingsModal],
  );
  const clearProvidersPreset = useCallback(() => {
    setProvidersPreset(null);
  }, []);
  const [noticesOpen, setNoticesOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [pendingChatPrompt, setPendingChatPrompt] =
    useState<PendingChatPrompt | null>(null);
  const [pendingChatThread, setPendingChatThread] =
    useState<PendingChatThread | null>(null);
  const [profileName, setProfileName] = useState("");
  const profile =
    state.profiles.find((p) => p.id === state.selectedProfile) ??
    state.profiles[0];
  const [section, tab = "overview"] = route.split("/");
  const [liveNotices, setLiveNotices] = useState<NotificationItem[]>([]);
  const liveNoticesRef = useRef(liveNotices);
  liveNoticesRef.current = liveNotices;
  const [liveUnreadCount, setLiveUnreadCount] = useState(0);
  const refreshLiveNotices = useCallback(async () => {
    if (core.mode !== "ready") return;
    if (typeof document !== "undefined" && document.hidden) return;
    try {
      const res = await listNotifications(core, { limit: 50 });
      setLiveNotices(res.notifications ?? []);
      setLiveUnreadCount(res.unreadCount ?? 0);
    } catch {
      // Non-fatal: keep last known notification state.
    }
  }, [core.mode, core.request]);
  useEffect(() => {
    if (core.mode !== "ready") {
      setLiveNotices((prev) => (prev.length === 0 ? prev : []));
      setLiveUnreadCount(0);
      return;
    }
    void refreshLiveNotices();
    const onVisible = () => {
      if (document.visibilityState === "visible") void refreshLiveNotices();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [core.mode, refreshLiveNotices]);
  useEffect(() => {
    if (noticesOpen && core.mode === "ready") {
      void refreshLiveNotices();
    }
  }, [noticesOpen, core.mode, refreshLiveNotices]);
  const markAllLiveNoticesRead = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      await markNotificationsRead(core, { all: true });
      setLiveNotices((prev) => prev.map((n) => ({ ...n, read: true })));
      setLiveUnreadCount(0);
    } catch {
      // Non-fatal.
    }
  }, [core.mode, core.request]);
  const markLiveNoticeRead = useCallback(
    async (id: string) => {
      if (core.mode !== "ready" || !id) return;
      try {
        await markNotificationsRead(core, { id });
        const wasUnread = liveNoticesRef.current.some(
          (n) => n.id === id && !n.read,
        );
        setLiveNotices((prev) =>
          prev.map((n) => (n.id === id && !n.read ? { ...n, read: true } : n)),
        );
        if (wasUnread) {
          setLiveUnreadCount((c) => Math.max(0, c - 1));
        }
      } catch {
        // Non-fatal.
      }
    },
    [core.mode, core.request],
  );
  const unread = liveUnreadCount;
  useEffect(() => {
    const fn = () => {
      const modalTab = settingsTabFromHash(window.location.hash);
      if (modalTab) {
        setSettingsModalTab(modalTab);
        return;
      }
      const next = getRoute();
      if (/^#terminals(\/(jupiter|hyperliquid))?$/.test(window.location.hash))
        window.history.replaceState(window.history.state, "", `#${next}`);
      if (
        next === "mine" &&
        window.location.hash !== "#mine" &&
        /^#terminals\/(satcoin|asset|loss)$/.test(window.location.hash)
      )
        window.history.replaceState(window.history.state, "", `#${next}`);
      setSettingsModalTab(null);
      setRoute(next);
    };
    fn();
    window.addEventListener("hashchange", fn);
    return () => window.removeEventListener("hashchange", fn);
  }, []);
  const launchChatPrompt = useCallback(
    (input: {
      profileId: string;
      title?: string;
      prompt: string;
      draftOnly?: boolean;
    }) => {
      setPendingChatPrompt({
        id: crypto.randomUUID(),
        profileId: input.profileId,
        title: input.title,
        prompt: input.prompt,
        draftOnly: input.draftOnly,
      });
      navigate("chat");
    },
    [navigate],
  );
  const clearChatPrompt = useCallback((id: string) => {
    setPendingChatPrompt((cur) => (cur?.id === id ? null : cur));
  }, []);
  const openChatThread = useCallback(
    (input: { profileId: string; threadId: string }) => {
      setPendingChatThread({
        id: crypto.randomUUID(),
        profileId: input.profileId,
        threadId: input.threadId,
      });
      navigate("chat");
    },
    [navigate],
  );
  const clearChatThread = useCallback((id: string) => {
    setPendingChatThread((cur) => (cur?.id === id ? null : cur));
  }, []);
  return useMemo(
    () => ({
      core,
      streamClient: streamClientRef.current ?? undefined,
      agents,
      state,
      dispatch,
      route,
      setupOpen,
      setSetupOpen,
      settingsModalTab,
      openSettingsModal,
      closeSettingsModal,
      providersOpen,
      setProvidersOpen,
      providersPreset,
      openProvidersWith,
      clearProvidersPreset,
      noticesOpen,
      setNoticesOpen,
      profileOpen,
      setProfileOpen,
      setToast,
      profileName,
      setProfileName,
      profile,
      section,
      tab,
      unread,
      liveNotices,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      navigate,
      notify,
      pendingChatPrompt,
      launchChatPrompt,
      clearChatPrompt,
      pendingChatThread,
      openChatThread,
      clearChatThread,
      appUpdate,
      setAppUpdate,
    }),
    [
      core,
      agents,
      appUpdate,
      state,
      dispatch,
      route,
      setupOpen,
      settingsModalTab,
      openSettingsModal,
      closeSettingsModal,
      providersOpen,
      setProvidersOpen,
      providersPreset,
      openProvidersWith,
      clearProvidersPreset,
      noticesOpen,
      profileOpen,
      setToast,
      profileName,
      profile,
      section,
      tab,
      unread,
      liveNotices,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      navigate,
      notify,
      pendingChatPrompt,
      launchChatPrompt,
      clearChatPrompt,
      pendingChatThread,
      openChatThread,
      clearChatThread,
    ],
  );
}
const WorkspaceContext = createContext<ReturnType<
  typeof useWorkspaceState
> | null>(null);
function WorkspaceCoreProvider({ children }: { children: ReactNode }) {
  const value = useWorkspaceState();
  return (
    <WorkspaceContext.Provider value={value}>
      {children}
    </WorkspaceContext.Provider>
  );
}
export function WorkspaceProvider({ children }: { children: ReactNode }) {
  return (
    <AIConnectionProvider>
      <WorkspaceToastProvider>
        <WorkspaceDraftsProvider>
          <WorkspaceCoreProvider>{children}</WorkspaceCoreProvider>
        </WorkspaceDraftsProvider>
      </WorkspaceToastProvider>
    </AIConnectionProvider>
  );
}
export function useWorkspace() {
  const value = useContext(WorkspaceContext);
  if (!value) throw new Error("Workspace provider is missing");
  return value;
}
