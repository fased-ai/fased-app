import { WorkspaceStreamContext } from "./workspace-stream";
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
import { useCore } from "./core";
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
import {
  dispatchOSNotification,
  getOSNotificationsEnabled,
  OS_NOTIFY_PREF_EVENT,
} from "./os-notifications";
import {
  playTradingSound,
  resolveNotificationSoundKind,
} from "./notifications-audio";
import { syncChartAppearanceAudio } from "./components/trade/chart-appearance";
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
type OverlayToastsValue = {
  overlayQueue: OverlayNotificationItem[];
  dismissOverlay: (id: string) => void;
  pauseOverlay: (id: string) => void;
  resumeOverlay: (id: string, durationMs: number) => void;
};
type NotificationActionsValue = {
  pushNotification: (opts: PushNotificationInput) => void;
  notify: (title: string, detail?: string) => void;
  setNoticesOpen: React.Dispatch<React.SetStateAction<boolean>>;
  isNoticesOpen: () => boolean;
  dismissOverlay: (id: string) => void;
  pauseOverlay: (id: string) => void;
  resumeOverlay: (id: string, durationMs: number) => void;
  markAllLiveNoticesRead: () => Promise<void>;
  markLiveNoticeRead: (id: string) => Promise<void>;
  markSourceLiveNoticesRead: (source: NotificationSource) => Promise<void>;
  clearLiveNotices: (source?: NotificationSource) => Promise<void>;
  loadMoreLiveNotices: () => Promise<void>;
  updateNotificationPrefs: (
    nextInput: NotificationPreferences,
  ) => Promise<NotificationPreferences>;
};
type NotificationsValue = {
  refreshLiveNotices: () => Promise<void>;
  noticesOpen: boolean;
  setNoticesOpen: React.Dispatch<React.SetStateAction<boolean>>;
  unread: number;
  liveNotices: NotificationItem[];
  canLoadMoreNotices: boolean;
  notificationPrefs: NotificationPreferences;
  updateNotificationPrefs: (
    nextInput: NotificationPreferences,
  ) => Promise<NotificationPreferences>;
  markAllLiveNoticesRead: () => Promise<void>;
  markLiveNoticeRead: (id: string) => Promise<void>;
  markSourceLiveNoticesRead: (source: NotificationSource) => Promise<void>;
  clearLiveNotices: (source?: NotificationSource) => Promise<void>;
  loadMoreLiveNotices: () => Promise<void>;
  pushNotification: (opts: PushNotificationInput) => void;
};
const NotificationActionsContext =
  createContext<NotificationActionsValue | null>(null);
const OverlayToastsContext = createContext<OverlayToastsValue | null>(null);
const NotificationsContext = createContext<NotificationsValue | null>(null);

export function useOverlayToasts() {
  const value = useContext(OverlayToastsContext);
  if (!value) throw new Error("Workspace notifications provider is missing");
  return value;
}

export function useNotifications() {
  const value = useContext(NotificationsContext);
  if (!value) throw new Error("Workspace notifications provider is missing");
  return value;
}

export function useNotificationActions() {
  const value = useContext(NotificationActionsContext);
  if (!value) throw new Error("Workspace notifications provider is missing");
  return value;
}

export function WorkspaceNotificationsProvider({
  children,
}: {
  children: ReactNode;
}) {
  const core = useCore();
  const streamClient = useContext(WorkspaceStreamContext);
  const coreRef = useRef(core);
  coreRef.current = core;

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
  const [noticesOpen, setNoticesOpen] = useState(false);
  const noticesOpenRef = useRef(noticesOpen);
  noticesOpenRef.current = noticesOpen;
  const isNoticesOpen = useCallback(() => noticesOpenRef.current, []);
  const [noticeLimit, setNoticeLimit] = useState(50);
  const noticeLimitRef = useRef(noticeLimit);
  noticeLimitRef.current = noticeLimit;

  const pushNotification = useCallback(
    (opts: PushNotificationInput) => {
      const curCore = coreRef.current;
      const prefs = notificationPrefsRef.current;
      const enginePref = prefs.engines[opts.source] ?? prefs.engines.system;
      const tone = resolveNotificationTone(opts.tone, opts.severity);
      const isKillSwitch =
        opts.kind === "kill_switch" || opts.eventKey === "kill_switch";
      const isExplicitToast = opts.styleOverride === "toast";

      if (!isKillSwitch && !isExplicitToast) {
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
        const dedupeWindowMs = isExplicitToast ? 2_000 : 30_000;
        for (const [k, at] of recentDedupeKeysRef.current.entries()) {
          if (nowMs - at > 30_000) recentDedupeKeysRef.current.delete(k);
        }
        const prevAt = recentDedupeKeysRef.current.get(dedupeKey);
        if (prevAt !== undefined && nowMs - prevAt < dedupeWindowMs) {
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
        (isExplicitToast || (!prefs.dnd && enginePref.channels.inApp)) &&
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
          approvalId: opts.approvalId,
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
        syncChartAppearanceAudio();
        const resolvedSound = resolveNotificationSoundKind({
          sound: opts.sound,
          source: opts.source,
          category: opts.category,
        });
        if (resolvedSound) {
          playTradingSound(resolvedSound, prefs.soundMode, {
            isImportant: opts.sound === "fill" || opts.sound === "error",
          });
        }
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
        if (curCore.mode === "ready") {
          void createNotification(curCore, {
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
    [scheduleOverlayDismiss],
  );

  const notifyUnified = useCallback(
    (title: string, detail?: string) => {
      pushNotification({
        source: "system",
        tone: "success",
        title,
        detail,
        durationMs: 4500,
        record: false,
      });
    },
    [pushNotification],
  );

  const refreshNotificationPrefs = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      const serverPrefs = await getNotificationPreferences(curCore);
      const norm = normalizeNotificationPreferences(serverPrefs);
      setNotificationPrefs(norm);
      saveCachedNotificationPreferences(norm);
    } catch {
      // Non-fatal: keep cached preferences.
    }
  }, []);

  const updateNotificationPrefs = useCallback(
    async (nextInput: NotificationPreferences) => {
      const curCore = coreRef.current;
      const norm = normalizeNotificationPreferences(nextInput);
      setNotificationPrefs(norm);
      saveCachedNotificationPreferences(norm);
      if (curCore.mode !== "ready") return norm;
      try {
        const saved = await saveNotificationPreferences(curCore, norm);
        const finalNorm = normalizeNotificationPreferences(saved);
        setNotificationPrefs(finalNorm);
        saveCachedNotificationPreferences(finalNorm);
        return finalNorm;
      } catch {
        return norm;
      }
    },
    [],
  );

  useEffect(() => {
    if (core.mode !== "ready") return;
    void refreshNotificationPrefs();
  }, [core.mode, core.instanceId, refreshNotificationPrefs]);

  const noticeGeneration = useRef(0);
  const refreshLiveNotices = useCallback(async (limitOverride?: number) => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    if (typeof document !== "undefined" && document.hidden) return;
    const generation = ++noticeGeneration.current;
    const limit = limitOverride ?? noticeLimitRef.current;
    try {
      const res = await listNotifications(curCore, { limit });
      if (
        generation !== noticeGeneration.current ||
        coreRef.current.mode !== "ready" ||
        coreRef.current.instanceId !== curCore.instanceId
      )
        return;
      setLiveNotices(res.notifications ?? []);
      setLiveUnreadCount(res.unreadCount ?? 0);
    } catch {
      // Non-fatal: keep last known notification state.
    }
  }, []);

  useEffect(() => {
    if (core.mode !== "ready" || !streamClient) return;
    let pending: ReturnType<typeof setTimeout> | undefined;
    const unsubscribe = streamClient.subscribe("automation", (msg) => {
      const payload = msg.payload as
        | {
            type?: string;
            source?: string;
            notification?: NotificationItem;
            state?: { killSwitchActive?: boolean };
          }
        | undefined;
      const changed =
        payload?.type === "notifications_changed" ||
        msg.event === "notifications_changed";
      if (changed || msg.gap) {
        // Revisions update an existing receipt. Never replay its toast or sound.
        noticeGeneration.current++;
        pending ??= setTimeout(() => {
          pending = undefined;
          void refreshLiveNotices();
        }, 60);
      }
      if (changed || !payload) return;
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
        noticeGeneration.current++;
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
        pushNotification(serverNotificationToPush(ntf));
      }
    });
    return () => {
      clearTimeout(pending);
      unsubscribe();
    };
  }, [
    core.mode,
    core.instanceId,
    streamClient,
    refreshNotificationPrefs,
    refreshLiveNotices,
    pushNotification,
  ]);

  const loadMoreLiveNotices = useCallback(async () => {
    const nextLimit = Math.min(200, noticeLimitRef.current + 50);
    noticeLimitRef.current = nextLimit;
    setNoticeLimit(nextLimit);
    await refreshLiveNotices(nextLimit);
  }, [refreshLiveNotices]);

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
    return () => {
      noticeGeneration.current++;
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [core.mode, core.instanceId, refreshLiveNotices]);

  useEffect(() => {
    if (noticesOpen && core.mode === "ready") {
      void refreshLiveNotices();
    }
  }, [noticesOpen, core.mode, refreshLiveNotices]);

  const markAllLiveNoticesRead = useCallback(async () => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready") return;
    try {
      await markNotificationsRead(curCore, { all: true });
      setLiveNotices((prev) => prev.map((n) => ({ ...n, read: true })));
      setLiveUnreadCount(0);
    } catch {
      // Non-fatal.
    }
  }, []);

  const markLiveNoticeRead = useCallback(async (id: string) => {
    const curCore = coreRef.current;
    if (curCore.mode !== "ready" || !id) return;
    try {
      await markNotificationsRead(curCore, { id });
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
  }, []);

  const clearLiveNotices = useCallback(async (source?: NotificationSource) => {
    const curCore = coreRef.current;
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
    if (curCore.mode !== "ready") return;
    try {
      await clearNotifications(curCore, source);
    } catch {
      // Non-fatal.
    }
  }, []);

  const markSourceLiveNoticesRead = useCallback(
    async (source: NotificationSource) => {
      const curCore = coreRef.current;
      if (curCore.mode !== "ready") return;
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
        targets.map((n) => markNotificationsRead(curCore, { id: n.id })),
      );
    },
    [],
  );

  const actionsValue = useMemo<NotificationActionsValue>(
    () => ({
      pushNotification,
      notify: notifyUnified,
      setNoticesOpen,
      isNoticesOpen,
      dismissOverlay,
      pauseOverlay,
      resumeOverlay,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      markSourceLiveNoticesRead,
      clearLiveNotices,
      loadMoreLiveNotices,
      updateNotificationPrefs,
    }),
    [
      pushNotification,
      notifyUnified,
      isNoticesOpen,
      dismissOverlay,
      pauseOverlay,
      resumeOverlay,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      markSourceLiveNoticesRead,
      clearLiveNotices,
      loadMoreLiveNotices,
      updateNotificationPrefs,
    ],
  );

  const overlayValue = useMemo<OverlayToastsValue>(
    () => ({
      overlayQueue,
      dismissOverlay,
      pauseOverlay,
      resumeOverlay,
    }),
    [overlayQueue, dismissOverlay, pauseOverlay, resumeOverlay],
  );

  const notificationsValue = useMemo<NotificationsValue>(
    () => ({
      noticesOpen,
      setNoticesOpen,
      unread: liveUnreadCount,
      liveNotices,
      canLoadMoreNotices,
      notificationPrefs,
      updateNotificationPrefs,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      markSourceLiveNoticesRead,
      clearLiveNotices,
      loadMoreLiveNotices,
      refreshLiveNotices,
      pushNotification,
    }),
    [
      noticesOpen,
      liveUnreadCount,
      liveNotices,
      canLoadMoreNotices,
      notificationPrefs,
      updateNotificationPrefs,
      markAllLiveNoticesRead,
      markLiveNoticeRead,
      markSourceLiveNoticesRead,
      clearLiveNotices,
      loadMoreLiveNotices,
      refreshLiveNotices,
      pushNotification,
    ],
  );

  return (
    <NotificationActionsContext.Provider value={actionsValue}>
      <OverlayToastsContext.Provider value={overlayValue}>
        <NotificationsContext.Provider value={notificationsValue}>
          {children}
        </NotificationsContext.Provider>
      </OverlayToastsContext.Provider>
    </NotificationActionsContext.Provider>
  );
}
