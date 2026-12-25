import { useWorkspaceRoute } from "./workspace-route";
export { settingsTabFromHash, type SettingsTab } from "./workspace-route";
import { useTradeSelection } from "./trade-selection";
import {
  WorkspaceStreamContext,
  WorkspaceStreamProvider,
} from "./workspace-stream";
import {
  WorkspaceNotificationsProvider,
  useNotificationActions,
} from "./workspace-notifications";
export {
  useNotifications,
  useOverlayToasts,
  useNotificationActions,
} from "./workspace-notifications";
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
import { isDevBuildVersion } from "./desktop-release";
import { useCore } from "./core";
import { AIConnectionProvider } from "./ai-connection";
import { useAgentProfilesV2 } from "./agents/useAgentProfilesV2";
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
    id: "operator",
    name: "Fased Assistant",
    role: "Research and planning",
    initials: "FA",
    color: "lime",
    provider: "none" as Provider,
  },
];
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
  const streamClient = useContext(WorkspaceStreamContext);
  const toastActions = useContext(WorkspaceToastActionsContext);
  const notificationActions = useNotificationActions();
  if (!toastActions) throw new Error("Workspace toast provider is missing");
  const { setToast } = toastActions;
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
  const {
    route,
    routeRef,
    section,
    tab,
    navigate,
    openSettingsModal,
    closeSettingsModal,
    settingsModalTab,
  } = useWorkspaceRoute();
  const tradeSelection = useTradeSelection();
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
        .request<{
          available?: boolean;
          canApply?: boolean;
          installedVersion?: string;
          latestVersion?: string;
        }>("updates/summary")
        .then((res) => {
          if (!active || !res) return;
          const installedVer =
            typeof res.installedVersion === "string"
              ? res.installedVersion.replace(/^v/i, "")
              : "";
          const unsignedDevBuild =
            res.canApply === false && isDevBuildVersion(installedVer);
          const avail = Boolean(res.available) && !unsignedDevBuild;
          const ver =
            avail && typeof res.latestVersion === "string"
              ? res.latestVersion
              : "";
          setAppUpdate({
            available: avail,
            latestVersion: ver,
          });
          if (avail && ver) {
            notificationActions.pushNotification({
              source: "system",
              category: "system",
              eventKey: "updates",
              tone: "info",
              title: `Fased ${ver} available`,
              detail: "Update ready in Settings -> Updates",
              actionLabel: "Update",
              actionRoute: "settings/updates",
              dedupeKey: `system:update:${ver}`,
              record: false,
            });
          }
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
  const providersOpen = route === "data/ai";
  const [providersPreset, setProvidersPreset] =
    useState<ProvidersPreset | null>(null);
  const setProvidersOpen = useCallback(
    (open: boolean) => {
      if (open) {
        navigate("data/ai");
      } else if (routeRef.current.startsWith("data/")) {
        navigate("overview");
      }
    },
    [navigate],
  );
  const openProvidersWith = useCallback(
    (preset?: ProvidersPreset) => {
      setProvidersPreset(preset ?? null);
      navigate("data/ai");
    },
    [navigate],
  );
  const clearProvidersPreset = useCallback(() => {
    setProvidersPreset(null);
  }, []);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [commandPaletteOpen, setCommandPaletteOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [pendingChatPrompt, setPendingChatPrompt] =
    useState<PendingChatPrompt | null>(null);
  const [pendingChatThread, setPendingChatThread] =
    useState<PendingChatThread | null>(null);
  const [profileName, setProfileName] = useState("");
  const profile =
    state.profiles.find((p) => p.id === state.selectedProfile) ??
    state.profiles[0];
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
        draftOnly: input.draftOnly ?? true,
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
      streamClient: streamClient ?? undefined,
      tradeSelection,
      agents,
      state,
      dispatch,
      route,
      settingsModalTab,
      openSettingsModal,
      closeSettingsModal,
      providersOpen,
      setProvidersOpen,
      providersPreset,
      openProvidersWith,
      clearProvidersPreset,
      setNoticesOpen: notificationActions.setNoticesOpen,
      isNoticesOpen: notificationActions.isNoticesOpen,
      shortcutsOpen,
      setShortcutsOpen,
      commandPaletteOpen,
      setCommandPaletteOpen,
      profileOpen,
      setProfileOpen,
      setToast,
      profileName,
      setProfileName,
      profile,
      section,
      tab,
      pushNotification: notificationActions.pushNotification,
      navigate,
      notify: notificationActions.notify,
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
      streamClient,
      tradeSelection,
      agents,
      appUpdate,
      state,
      dispatch,
      route,
      settingsModalTab,
      openSettingsModal,
      closeSettingsModal,
      providersOpen,
      setProvidersOpen,
      providersPreset,
      openProvidersWith,
      clearProvidersPreset,
      notificationActions,
      shortcutsOpen,
      commandPaletteOpen,
      profileOpen,
      setToast,
      profileName,
      profile,
      section,
      tab,
      navigate,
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
  const { instanceId } = useCore();
  return (
    <AIConnectionProvider>
      <WorkspaceStreamProvider key={instanceId}>
        <WorkspaceToastProvider>
          <WorkspaceNotificationsProvider>
            <WorkspaceDraftsProvider>
              <WorkspaceCoreProvider>{children}</WorkspaceCoreProvider>
            </WorkspaceDraftsProvider>
          </WorkspaceNotificationsProvider>
        </WorkspaceToastProvider>
      </WorkspaceStreamProvider>
    </AIConnectionProvider>
  );
}
export function useWorkspace() {
  const value = useContext(WorkspaceContext);
  if (!value) throw new Error("Workspace provider is missing");
  return value;
}
