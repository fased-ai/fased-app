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
import {
  clearNotifications,
  createNotification,
  getNotificationPreferences,
  listNotifications,
  markNotificationsRead,
  saveNotificationPreferences,
  type NotificationItem,
  type NotificationPreferences,
  type NotificationSource,
} from "./automation";
import { FasedStreamClient } from "./stream-store";
import {
  dispatchOSNotification,
  getOSNotificationsEnabled,
  OS_NOTIFY_PREF_EVENT,
} from "./os-notifications";
import { playTradingSound } from "./notifications-audio";
import {
  loadCachedNotificationPreferences,
  normalizeNotificationPreferences,
  resolveDismissDurationMs,
  resolveEffectiveNotificationStyle,
  resolveNotificationSource,
  resolveNotificationTone,
  saveCachedNotificationPreferences,
  serverNotificationToPush,
  type OverlayNotificationItem,
  type PushNotificationInput,
} from "./notifications";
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
  "general" | "shortcuts" | "security" | "updates" | "diagnostics";

export function settingsTabFromHash(rawHash: string): SettingsTab | null {
  const clean = rawHash.replace(/^#/, "").split("?")[0] ?? "";
  switch (clean) {
    case "settings":
    case "settings/general":
      return "general";
    case "settings/shortcuts":
      return "shortcuts";
    case "settings/security":
    case "settings/instance":
    case "settings/connection":
      return "security";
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
    providers: "data/ai",
    "settings/providers": "data/ai",
    data: "data/ai",
    "settings/data": "data/exchanges",
    notifications: "notifications/inbox",
    "settings/notifications": "notifications/rules",
    agents: "chat/agents",
    "agents/settings": "chat/agents",
    "settings/agents": "chat/agents",
    "settings/cloud": "chat/agents",
    "settings/api": "chat/agents",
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
    worldmap: "news/map",
    predictions: "news",
    lab: "strategies",
    "lab/scripts": "strategies",
    "trade/strategies": "strategies",
    "strategies/scripts": "strategies",
    indicators: "strategies/indicators",
    "lab/indicators": "strategies/indicators",
    "trade/indicators": "strategies/indicators",
    "lab/desk": "trade",
    "trade/desk": "trade",
    "lab/journal": "journal",
    "trade/journal": "journal",
    pools: "wallets/solana",
    defi: "wallets/solana",
    "trade/pools": "wallets/solana",
    "trade/intel": "news/intel",
    quantlab: "strategies",
    desk: "trade",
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
  return /^(overview|mine(\/(assets|strategies|portfolio|stake))?|trade|strategies(\/indicators)?|journal|tasks|news(\/(wire|map|intel|macro|pulse|predictions|study))?|chat(\/agents)?|data(\/(ai|exchanges|macro|solana|custom|quotas))?|notifications(\/(inbox|rules|telegram|webhooks))?|wallets\/(overview|accounts|permissions|security|activity|solana|evm|api|watch|usage))$/.test(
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
  const { setToast } = toastActions;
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
  const osNotifyEnabledRef = useRef(osNotifyEnabled);
  osNotifyEnabledRef.current = osNotifyEnabled;
  useEffect(() => {
    const syncPref = () => setOsNotifyEnabled(getOSNotificationsEnabled());
    window.addEventListener(OS_NOTIFY_PREF_EVENT, syncPref);
    window.addEventListener("storage", syncPref);
    return () => {
      window.removeEventListener(OS_NOTIFY_PREF_EVENT, syncPref);
      window.removeEventListener("storage", syncPref);
    };
  }, []);

  const [notificationPrefs, setNotificationPrefs] =
    useState<NotificationPreferences>(() =>
      loadCachedNotificationPreferences(),
    );
  const notificationPrefsRef = useRef(notificationPrefs);
  notificationPrefsRef.current = notificationPrefs;

  const [overlayQueue, setOverlayQueue] = useState<OverlayNotificationItem[]>(
    [],
  );
  const overlaySeqRef = useRef(0);
  const overlayTimersRef = useRef<Map<string, number>>(new Map());
  const recentDedupeKeysRef = useRef<Map<string, number>>(new Map());

  const dismissOverlay = useCallback((id: string) => {
    const timer = overlayTimersRef.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      overlayTimersRef.current.delete(id);
    }
    setOverlayQueue((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const scheduleOverlayDismiss = useCallback((id: string, ms: number) => {
    if (ms <= 0) return;
    const existing = overlayTimersRef.current.get(id);
    if (existing !== undefined) window.clearTimeout(existing);
    const timer = window.setTimeout(() => {
      overlayTimersRef.current.delete(id);
      setOverlayQueue((prev) => prev.filter((item) => item.id !== id));
    }, ms);
    overlayTimersRef.current.set(id, timer);
  }, []);

  const pauseOverlay = useCallback((id: string) => {
    const existing = overlayTimersRef.current.get(id);
    if (existing !== undefined) {
      window.clearTimeout(existing);
      overlayTimersRef.current.delete(id);
    }
  }, []);

  const resumeOverlay = useCallback(
    (id: string, durationMs: number) => {
      if (durationMs <= 0) return;
      scheduleOverlayDismiss(
        id,
        Math.min(4500, Math.max(2500, durationMs / 2)),
      );
    },
    [scheduleOverlayDismiss],
  );

  useEffect(() => {
    const timers = overlayTimersRef.current;
    return () => {
      for (const timer of timers.values()) window.clearTimeout(timer);
      timers.clear();
    };
  }, []);

  const [liveNotices, setLiveNotices] = useState<NotificationItem[]>([]);
  const liveNoticesRef = useRef(liveNotices);
  liveNoticesRef.current = liveNotices;
  const [liveUnreadCount, setLiveUnreadCount] = useState(0);

  const pushNotification = useCallback(
    (opts: PushNotificationInput) => {
      const prefs = notificationPrefsRef.current;
      const enginePref = prefs.engines[opts.source] ?? prefs.engines.system;
      const tone = resolveNotificationTone(opts.tone, opts.severity);
      const isKillSwitch =
        opts.kind === "kill_switch" || opts.eventKey === "kill_switch";

      if (!isKillSwitch) {
        if (!enginePref.enabled) return;
        if (
          opts.eventKey &&
          opts.eventKey in enginePref.events &&
          enginePref.events[opts.eventKey] === false
        ) {
          return;
        }
      }

      const nowMs = Date.now();
      const dedupeKey =
        opts.dedupeKey?.trim() ||
        (opts.record !== false
          ? `ui-${opts.source}-${nowMs}-${++overlaySeqRef.current}`
          : "");
      if (dedupeKey) {
        for (const [k, at] of recentDedupeKeysRef.current.entries()) {
          if (nowMs - at > 30_000) recentDedupeKeysRef.current.delete(k);
        }
        if (recentDedupeKeysRef.current.has(dedupeKey)) {
          return;
        }
        recentDedupeKeysRef.current.set(dedupeKey, nowMs);
      }

      const effectiveStyle = resolveEffectiveNotificationStyle(
        {
          source: opts.source,
          category: opts.category,
          kind: opts.kind,
          tone,
          severity: opts.severity,
          styleOverride: opts.styleOverride,
          eventKey: opts.eventKey,
        },
        enginePref,
      );

      if (
        !prefs.dnd &&
        enginePref.channels.inApp &&
        effectiveStyle !== "off" &&
        effectiveStyle !== "inbox"
      ) {
        const id = opts.id || `ov-${++overlaySeqRef.current}`;
        const durationMs = resolveDismissDurationMs(
          prefs.dismissPreset,
          tone,
          effectiveStyle,
          opts.durationMs,
        );
        const item: OverlayNotificationItem = {
          id,
          source: opts.source,
          style: effectiveStyle,
          tone,
          category: opts.category,
          icon: opts.icon,
          title: opts.title,
          detail: opts.detail,
          ticker: opts.ticker,
          txSignature: opts.txSignature,
          roundSlot: opts.roundSlot,
          actionLabel: opts.actionLabel,
          actionRoute: opts.actionRoute,
          onAction: opts.onAction,
          durationMs,
          persistent: durationMs === 0,
          dedupeKey: dedupeKey || undefined,
        };
        setOverlayQueue((prev) => {
          const filtered = dedupeKey
            ? prev.filter((x) => x.dedupeKey !== dedupeKey)
            : prev;
          const byStyle = (s: OverlayNotificationItem["style"], max: number) =>
            filtered.filter((x) => x.style === s).slice(-(max - 1));
          if (item.style === "toast") {
            const others = filtered.filter((x) => x.style !== "toast");
            return [
              ...others,
              ...byStyle("toast", prefs.maxVisibleToasts),
              item,
            ];
          }
          if (item.style === "ticker") {
            const others = filtered.filter((x) => x.style !== "ticker");
            return [...others, item];
          }
          if (item.style === "pill") {
            const others = filtered.filter((x) => x.style !== "pill");
            return [...others, ...byStyle("pill", 3), item];
          }
          return [...filtered.slice(-11), item];
        });
        scheduleOverlayDismiss(id, durationMs);
      }

      if (!prefs.dnd && enginePref.channels.sound && opts.sound) {
        playTradingSound(opts.sound, prefs.soundMode);
      }

      if (osNotifyEnabledRef.current && enginePref.channels.osPush) {
        dispatchOSNotification(
          opts.id || dedupeKey || `os-${nowMs}`,
          opts.title,
          opts.detail,
          false,
          prefs.osPushOnlyWhenHidden,
        );
      }

      if (opts.record !== false) {
        const localItem: NotificationItem = {
          id: opts.id || dedupeKey || `local-${nowMs}`,
          source: opts.source,
          category: opts.category,
          kind: opts.kind || opts.source,
          severity:
            opts.severity ??
            (tone === "error" ? "critical" : tone === "warn" ? "warn" : "info"),
          tone,
          sound: opts.sound,
          eventKey: opts.eventKey,
          title: opts.title,
          body: opts.detail ?? "",
          ticker: opts.ticker,
          venue: opts.venue,
          txSignature: opts.txSignature,
          actionRoute: opts.actionRoute,
          actionLabel: opts.actionLabel,
          dedupeKey: dedupeKey || undefined,
          urgency: opts.urgency ?? (tone === "error" ? 0.9 : 0.6),
          read: false,
          untrusted: false,
          createdAt: Math.floor(nowMs / 1000),
        };
        setLiveNotices((prev) => {
          if (
            prev.some(
              (x) =>
                x.id === localItem.id ||
                (dedupeKey && x.dedupeKey === dedupeKey),
            )
          ) {
            return prev;
          }
          setLiveUnreadCount((c) => c + 1);
          return [localItem, ...prev].slice(0, 80);
        });
        if (core.mode === "ready") {
          void createNotification(core, {
            source: opts.source,
            category: opts.category,
            kind: opts.kind || opts.source,
            severity:
              opts.severity ??
              (tone === "error"
                ? "critical"
                : tone === "warn"
                  ? "warn"
                  : "info"),
            tone,
            sound: opts.sound,
            eventKey: opts.eventKey,
            title: opts.title,
            body: opts.detail,
            ticker: opts.ticker,
            venue: opts.venue,
            txSignature: opts.txSignature,
            actionRoute: opts.actionRoute,
            actionLabel: opts.actionLabel,
            dedupeKey: dedupeKey || undefined,
            urgency: opts.urgency,
          })
            .then((saved) => {
              if (!saved?.id) return;
              recentDedupeKeysRef.current.set(saved.id, Date.now());
              setLiveNotices((prev) => {
                const idx = prev.findIndex(
                  (x) =>
                    x.id === localItem.id ||
                    (dedupeKey && x.dedupeKey === dedupeKey) ||
                    x.id === saved.id,
                );
                if (idx === -1) return [saved, ...prev].slice(0, 80);
                const copy = [...prev];
                copy[idx] = saved;
                return copy;
              });
            })
            .catch(() => {
              // Keep optimistic local notification if server persistence failed cleanly.
            });
        }
      }
    },
    [core.mode, core.request, scheduleOverlayDismiss],
  );

  const pushNotificationRef = useRef(pushNotification);
  pushNotificationRef.current = pushNotification;

  const notifyUnified = useCallback((title: string, detail?: string) => {
    pushNotificationRef.current({
      source: "system",
      tone: "success",
      title,
      detail,
      durationMs: 4500,
      record: false,
    });
  }, []);

  const refreshNotificationPrefs = useCallback(async () => {
    if (core.mode !== "ready") return;
    try {
      const serverPrefs = await getNotificationPreferences(core);
      const norm = normalizeNotificationPreferences(serverPrefs);
      setNotificationPrefs(norm);
      saveCachedNotificationPreferences(norm);
    } catch {
      // Non-fatal: keep cached preferences.
    }
  }, [core.mode, core.request]);

  const updateNotificationPrefs = useCallback(
    async (nextInput: NotificationPreferences) => {
      const norm = normalizeNotificationPreferences(nextInput);
      setNotificationPrefs(norm);
      saveCachedNotificationPreferences(norm);
      if (core.mode !== "ready") return norm;
      try {
        const saved = await saveNotificationPreferences(core, norm);
        const finalNorm = normalizeNotificationPreferences(saved);
        setNotificationPrefs(finalNorm);
        saveCachedNotificationPreferences(finalNorm);
        return finalNorm;
      } catch {
        return norm;
      }
    },
    [core.mode, core.request],
  );

  useEffect(() => {
    if (core.mode !== "ready") return;
    void refreshNotificationPrefs();
  }, [core.mode, core.instanceId, refreshNotificationPrefs]);

  useEffect(() => {
    if (core.mode !== "ready" || !streamClientRef.current) return;
    return streamClientRef.current.subscribe("automation", (msg) => {
      const payload = msg.payload as
        | {
            type?: string;
            source?: string;
            notification?: NotificationItem;
            state?: { killSwitchActive?: boolean };
          }
        | undefined;
      if (!payload) return;
      if (payload.type === "state_changed") {
        if (payload.state && !payload.state.killSwitchActive) {
          setOverlayQueue((prev) =>
            prev.filter(
              (x) =>
                x.category !== "security" &&
                x.category !== "kill_switch" &&
                !x.title.toLowerCase().includes("kill switch"),
            ),
          );
        }
        return;
      }
      if (payload.type === "preferences_updated") {
        void refreshNotificationPrefs();
        return;
      }
      if (payload.type === "notifications_cleared") {
        const clearedSource = (payload.source || "").trim();
        if (clearedSource) {
          const next = liveNoticesRef.current.filter(
            (n) =>
              resolveNotificationSource(n.source, n.kind) !== clearedSource,
          );
          setLiveNotices(next);
          setLiveUnreadCount(next.filter((n) => !n.read).length);
        } else {
          setLiveNotices([]);
          setLiveUnreadCount(0);
        }
        return;
      }
      const ntf = payload.notification;
      if (!ntf?.id || !ntf.title) return;

      const alreadyRenderedLocally =
        recentDedupeKeysRef.current.has(ntf.id) ||
        (ntf.dedupeKey
          ? recentDedupeKeysRef.current.has(ntf.dedupeKey)
          : false);

      setLiveNotices((prev) => {
        const existingIdx = prev.findIndex(
          (x) =>
            x.id === ntf.id ||
            (ntf.dedupeKey ? x.dedupeKey === ntf.dedupeKey : false),
        );
        if (existingIdx !== -1) {
          const copy = [...prev];
          copy[existingIdx] = ntf;
          return copy;
        }
        if (!ntf.read) {
          setLiveUnreadCount((c) => c + 1);
        }
        return [ntf, ...prev].slice(0, 80);
      });

      if (!alreadyRenderedLocally) {
        pushNotificationRef.current(serverNotificationToPush(ntf));
      }
    });
  }, [core.mode, refreshNotificationPrefs]);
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
            pushNotificationRef.current({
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
  const providersOpen = route === "data/ai";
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
  const [noticesOpen, setNoticesOpen] = useState(false);
  const [noticeLimit, setNoticeLimit] = useState(50);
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
  const [section, tab = "overview"] = route.split("/");
  const refreshLiveNotices = useCallback(
    async (limitOverride?: number) => {
      if (core.mode !== "ready") return;
      if (typeof document !== "undefined" && document.hidden) return;
      const limit = limitOverride ?? noticeLimit;
      try {
        const res = await listNotifications(core, { limit });
        setLiveNotices(res.notifications ?? []);
        setLiveUnreadCount(res.unreadCount ?? 0);
      } catch {
        // Non-fatal: keep last known notification state.
      }
    },
    [core.mode, core.request, noticeLimit],
  );
  const loadMoreLiveNotices = useCallback(async () => {
    const nextLimit = Math.min(200, noticeLimit + 50);
    setNoticeLimit(nextLimit);
    await refreshLiveNotices(nextLimit);
  }, [noticeLimit, refreshLiveNotices]);
  const canLoadMoreNotices =
    liveNotices.length >= noticeLimit && noticeLimit < 200;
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
  const clearLiveNotices = useCallback(
    async (source?: NotificationSource) => {
      if (source) {
        const next = liveNoticesRef.current.filter(
          (n) => resolveNotificationSource(n.source, n.kind) !== source,
        );
        setLiveNotices(next);
        setLiveUnreadCount(next.filter((n) => !n.read).length);
      } else {
        setLiveNotices([]);
        setLiveUnreadCount(0);
      }
      if (core.mode !== "ready") return;
      try {
        await clearNotifications(core, source);
      } catch {
        // Non-fatal.
      }
    },
    [core.mode, core.request],
  );
  const markSourceLiveNoticesRead = useCallback(
    async (source: NotificationSource) => {
      if (core.mode !== "ready") return;
      const targets = liveNoticesRef.current.filter(
        (n) =>
          !n.read && resolveNotificationSource(n.source, n.kind) === source,
      );
      if (targets.length === 0) return;
      const targetIds = new Set(targets.map((t) => t.id));
      setLiveNotices((prev) =>
        prev.map((n) => (targetIds.has(n.id) ? { ...n, read: true } : n)),
      );
      setLiveUnreadCount((c) => Math.max(0, c - targets.length));
      await Promise.allSettled(
        targets.map((n) => markNotificationsRead(core, { id: n.id })),
      );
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
      unread,
      liveNotices,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      markSourceLiveNoticesRead,
      clearLiveNotices,
      loadMoreLiveNotices,
      canLoadMoreNotices,
      notificationPrefs,
      updateNotificationPrefs,
      overlayQueue,
      pushNotification,
      dismissOverlay,
      pauseOverlay,
      resumeOverlay,
      navigate,
      notify: notifyUnified,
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
      settingsModalTab,
      openSettingsModal,
      closeSettingsModal,
      providersOpen,
      setProvidersOpen,
      providersPreset,
      openProvidersWith,
      clearProvidersPreset,
      noticesOpen,
      shortcutsOpen,
      commandPaletteOpen,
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
      markSourceLiveNoticesRead,
      clearLiveNotices,
      loadMoreLiveNotices,
      canLoadMoreNotices,
      notificationPrefs,
      updateNotificationPrefs,
      overlayQueue,
      pushNotification,
      dismissOverlay,
      pauseOverlay,
      resumeOverlay,
      navigate,
      notifyUnified,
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
