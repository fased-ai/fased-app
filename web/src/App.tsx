import { Suspense, useEffect, useRef, useState, type ReactNode } from "react";
import { lazyWithRetry } from "./lib/chunk-recovery";
import { ShellFooterVersion } from "./components/ShellFooterVersion";
import { ShellNavigation } from "./components/ShellNavigation";
import { StatusDotRail, type StatusDotItem } from "./components/StatusDotRail";
import { UIProvider, useUI } from "./ui-preferences";
import { Check, X } from "./icons";
import {
  useWorkspace,
  useWorkspaceToast,
  WorkspaceProvider,
} from "./workspace";
import { WorkspaceDialogs } from "./components/WorkspaceDialogs";
import { NotificationViewport } from "./components/NotificationViewport";
import { CoreProvider } from "./core";
import { CoreGate } from "./components/CoreGate";
import { resolvePopoutFromHash } from "./trade-workspaces";
import { ErrorBoundary } from "./components/ErrorBoundary";
import {
  WorkspaceTelemetryProvider,
  useWorkspaceTelemetrySlots,
} from "./components/WorkspaceTelemetry";

const Overview = lazyWithRetry(() =>
  import("./pages/Overview").then((m) => ({ default: m.Overview })),
);

const Wallets = lazyWithRetry(() =>
  import("./pages/Wallets").then((m) => ({ default: m.Wallets })),
);
const TradeWorkspace = lazyWithRetry(() =>
  import("./pages/TradeWorkspace").then((m) => ({
    default: m.TradeWorkspace,
  })),
);
const NewsWorkspace = lazyWithRetry(() =>
  import("./pages/NewsWorkspace").then((m) => ({
    default: m.NewsWorkspace,
  })),
);
const TasksWorkspace = lazyWithRetry(() =>
  import("./pages/TasksWorkspace").then((m) => ({
    default: m.TasksWorkspace,
  })),
);
const MineWorkspace = lazyWithRetry(() =>
  import("./pages/MineWorkspace").then((m) => ({
    default: m.MineWorkspace,
  })),
);
const ChatWorkspace = lazyWithRetry(() =>
  import("./components/chat/ChatWorkspace").then((m) => ({
    default: m.ChatWorkspace,
  })),
);
const DataApisWorkspace = lazyWithRetry(() =>
  import("./pages/DataApisWorkspace").then((m) => ({
    default: m.DataApisWorkspace,
  })),
);
const NotificationsWorkspace = lazyWithRetry(() =>
  import("./pages/NotificationsWorkspace").then((m) => ({
    default: m.NotificationsWorkspace,
  })),
);
const StrategiesWorkspace = lazyWithRetry(() =>
  import("./pages/StrategiesWorkspace").then((m) => ({
    default: m.StrategiesWorkspace,
  })),
);
const JournalWorkspace = lazyWithRetry(() =>
  import("./pages/JournalWorkspace").then((m) => ({
    default: m.JournalWorkspace,
  })),
);

function WorkspaceToast() {
  const { t } = useUI();
  const { toast, setToast } = useWorkspaceToast();
  if (!toast) return null;
  return (
    <div className="toast" role="status">
      <Check size={16} />
      {toast}
      <button
        className="icon-button"
        aria-label={t("Dismiss notification")}
        onClick={() => setToast("")}
      >
        <X size={14} />
      </button>
    </div>
  );
}

function WorkspaceShell() {
  const { t, resolvedTheme, preferences, update } = useUI();
  const {
    core,
    section,
    navigate,
    isNoticesOpen,
    setNoticesOpen,
    shortcutsOpen,
    setShortcutsOpen,
    commandPaletteOpen,
    setCommandPaletteOpen,
    settingsModalTab,
    openSettingsModal,
    closeSettingsModal,
    pushNotification,
  } = useWorkspace();
  const gChordTimerRef = useRef<number>(0);
  const gChordActiveRef = useRef(false);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (
        (e.metaKey || e.ctrlKey) &&
        !e.altKey &&
        e.key.toLowerCase() === "k"
      ) {
        e.preventDefault();
        gChordActiveRef.current = false;
        setNoticesOpen(false);
        setShortcutsOpen(false);
        setCommandPaletteOpen((prev) => !prev);
        return;
      }
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      const tag = target?.tagName;
      const editable =
        tag === "INPUT" ||
        tag === "TEXTAREA" ||
        tag === "SELECT" ||
        Boolean(target?.isContentEditable);

      if (e.key === "Escape") {
        gChordActiveRef.current = false;
        if (commandPaletteOpen) {
          setCommandPaletteOpen(false);
        }
        if (shortcutsOpen) {
          setShortcutsOpen(false);
        }
        if (settingsModalTab && !document.querySelector("dialog[open]")) {
          closeSettingsModal();
        }
        return;
      }

      if (editable) return;

      if (e.key === "?") {
        e.preventDefault();
        gChordActiveRef.current = false;
        setNoticesOpen(false);
        setCommandPaletteOpen(false);
        setShortcutsOpen((prev) => !prev);
        return;
      }

      if (
        shortcutsOpen ||
        settingsModalTab ||
        isNoticesOpen() ||
        commandPaletteOpen
      )
        return;

      const lower = e.key.toLowerCase();

      if (preferences.shortcuts.global) {
        if (gChordActiveRef.current) {
          gChordActiveRef.current = false;
          window.clearTimeout(gChordTimerRef.current);
          const routeMap: Record<string, string> = {
            d: "overview",
            m: "mine",
            t: "trade",
            k: "tasks",
            n: "news",
            c: "chat",
            w: "wallets/overview",
          };
          const targetRoute = routeMap[lower];
          if (targetRoute) {
            e.preventDefault();
            navigate(targetRoute);
            return;
          }
        }

        if (!e.shiftKey && lower === "g") {
          gChordActiveRef.current = true;
          window.clearTimeout(gChordTimerRef.current);
          gChordTimerRef.current = window.setTimeout(() => {
            gChordActiveRef.current = false;
          }, 900);
          return;
        }

        if (e.key === ",") {
          e.preventDefault();
          openSettingsModal("general");
          return;
        }

        if (e.shiftKey && e.key.toUpperCase() === "N") {
          e.preventDefault();
          setNoticesOpen((prev) => !prev);
          return;
        }

        if (
          (section === "overview" || section === "news") &&
          !e.shiftKey &&
          lower === "r"
        ) {
          e.preventDefault();
          window.dispatchEvent(new CustomEvent("fased:workspace-refresh"));
          return;
        }
      }

      const activeScope =
        section === "trade" ||
        section === "news" ||
        section === "tasks" ||
        section === "chat"
          ? section
          : null;
      if (!activeScope || !preferences.shortcuts[activeScope]) return;

      if (
        (activeScope === "trade" || activeScope === "news") &&
        !e.shiftKey &&
        lower === "f"
      ) {
        e.preventDefault();
        update({
          layoutPreset:
            preferences.layoutPreset === "flipped" ? "default" : "flipped",
        });
        return;
      }

      if (e.key === "/") {
        const focusEl = document.querySelector<HTMLElement>(
          '#main-content [data-shortcut-search], #main-content input[type="search"], #main-content input[placeholder*="Search" i], #main-content textarea',
        );
        if (focusEl) {
          e.preventDefault();
          focusEl.focus();
          if (focusEl instanceof HTMLInputElement) focusEl.select();
        }
        return;
      }

      if (
        (activeScope === "trade" ||
          activeScope === "news" ||
          activeScope === "tasks") &&
        !e.shiftKey &&
        lower === "r"
      ) {
        e.preventDefault();
        window.dispatchEvent(new CustomEvent("fased:workspace-refresh"));
        const refreshBtn = document.querySelector<HTMLButtonElement>(
          '#main-content .wt-subbar button[aria-label*="Sync" i], #main-content .wt-subbar button[aria-label*="Refresh" i], #main-content .wt-subbar button[title*="Refresh" i]',
        );
        if (refreshBtn && !refreshBtn.disabled) {
          refreshBtn.click();
        }
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.clearTimeout(gChordTimerRef.current);
    };
  }, [
    closeSettingsModal,
    isNoticesOpen,
    navigate,
    openSettingsModal,
    preferences.layoutPreset,
    preferences.shortcuts,
    section,
    setNoticesOpen,
    setShortcutsOpen,
    settingsModalTab,
    shortcutsOpen,
    update,
  ]);
  const { setLeftEl, setRightEl } = useWorkspaceTelemetrySlots();
  const [online, setOnline] = useState(
    typeof navigator === "undefined" ? true : navigator.onLine !== false,
  );
  const [isTradePopout, setIsTradePopout] = useState(
    () =>
      typeof window !== "undefined" &&
      Boolean(resolvePopoutFromHash(window.location.hash).popout),
  );
  useEffect(() => {
    const sync = () =>
      setIsTradePopout(
        Boolean(resolvePopoutFromHash(window.location.hash).popout),
      );
    sync();
    window.addEventListener("hashchange", sync);
    return () => window.removeEventListener("hashchange", sync);
  }, [section]);
  const wasOnlineRef = useRef(online);
  useEffect(() => {
    const onOnline = () => {
      setOnline(true);
      if (!wasOnlineRef.current) {
        wasOnlineRef.current = true;
        pushNotification({
          source: "system",
          eventKey: "connection",
          tone: "success",
          title: t("Connection restored"),
          durationMs: 4000,
          record: false,
          dedupeKey: "system:net:online",
        });
      }
    };
    const onOffline = () => {
      setOnline(false);
      if (wasOnlineRef.current) {
        wasOnlineRef.current = false;
        pushNotification({
          source: "system",
          eventKey: "connection",
          severity: "critical",
          tone: "error",
          title: t("Offline"),
          detail: t("Check your network connection."),
          dedupeKey: "system:net:offline",
          record: false,
        });
      }
    };
    window.addEventListener("online", onOnline);
    window.addEventListener("offline", onOffline);
    return () => {
      window.removeEventListener("online", onOnline);
      window.removeEventListener("offline", onOffline);
    };
  }, [pushNotification, t]);
  useEffect(() => {
    const labels: Record<string, string> = {
      overview: t("Dashboard"),
      mine: t("Mine"),
      trade: t("Trade"),
      strategies: t("Strategies"),
      journal: t("Journal"),
      tasks: t("Tasks"),
      news: t("News"),
      chat: t("Chat"),
      agents: t("Chat"),
      wallets: t("Wallets"),
      data: t("Data & APIs"),
      notifications: t("Notifications"),
    };
    const label = labels[section] || "";
    document.title = label ? `Fased · ${label}` : "Fased";
  }, [section, t]);

  return (
    <>
      <a
        className="skip-link"
        href="#main-content"
        onClick={(e) => {
          e.preventDefault();
          document.getElementById("main-content")?.focus();
        }}
      >
        {t("Skip to workspace")}
      </a>
      <div
        className={`workspace-shell ${isTradePopout ? "is-trade-popout" : ""}`}
        data-theme-mode={resolvedTheme}
      >
        {!isTradePopout && <ShellNavigation online={online} />}
        <div className="shell-body">
          {!online && (
            <div className="storage-warning" role="status">
              {t("Offline — waiting to reconnect")}
            </div>
          )}
          {core.error && core.mode === "ready" && (
            <div className="storage-warning" role="alert">
              {core.error}
            </div>
          )}
          <main id="main-content" tabIndex={-1} className="main-content">
            {section === "overview" ? (
              <LocalizedErrorBoundary key="err-overview">
                <Suspense
                  key="overview"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <Overview />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "mine" ? (
              <LocalizedErrorBoundary key="err-mine">
                <Suspense
                  key="mine"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <MineWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "trade" ? (
              <LocalizedErrorBoundary key="err-trade">
                <Suspense
                  key="trade"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <TradeWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "strategies" ? (
              <LocalizedErrorBoundary key="err-strategies">
                <Suspense
                  key="strategies"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <StrategiesWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "journal" ? (
              <LocalizedErrorBoundary key="err-journal">
                <Suspense
                  key="journal"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <JournalWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "tasks" ? (
              <LocalizedErrorBoundary key="err-tasks">
                <Suspense
                  key="tasks"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <TasksWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "news" ? (
              <LocalizedErrorBoundary key="err-news">
                <Suspense
                  key="news"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <NewsWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "chat" || section === "agents" ? (
              <LocalizedErrorBoundary key="err-chat">
                <Suspense
                  key="chat"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <ChatWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "wallets" ? (
              <LocalizedErrorBoundary key="err-wallets">
                <Suspense
                  key="wallets"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <Wallets />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "data" ? (
              <LocalizedErrorBoundary key="err-data">
                <Suspense
                  key="data"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <DataApisWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : section === "notifications" ? (
              <LocalizedErrorBoundary key="err-notifications">
                <Suspense
                  key="notifications"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <NotificationsWorkspace />
                </Suspense>
              </LocalizedErrorBoundary>
            ) : (
              <LocalizedErrorBoundary key="err-fallback-overview">
                <Suspense
                  key="fallback-overview"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <Overview />
                </Suspense>
              </LocalizedErrorBoundary>
            )}
          </main>
          {!isTradePopout && (
            <footer className="shell-footer" aria-label={t("Status")}>
              <div className="shell-footer-left">
                <StatusDotRail
                  items={
                    [
                      {
                        id: "core",
                        label: t("Core"),
                        tone:
                          !online || core.mode === "error"
                            ? "danger"
                            : core.mode === "ready"
                              ? "ok"
                              : "warn",
                        dataLocation: core.connection?.location ?? "preview",
                        dataStatus:
                          !online || core.mode === "error"
                            ? "offline"
                            : core.mode === "ready"
                              ? "live"
                              : "preview",
                        tooltip: !online
                          ? `${t("Core")} · ${t("Offline")}`
                          : core.mode === "ready"
                            ? `${t("Core")} · ${t(core.connection?.location === "remote" ? "Remote" : "Local")} ${t("Connected")}`
                            : `${t("Core")} · ${t("Preview")}`,
                        alertText:
                          !online || core.mode === "error"
                            ? t("Offline")
                            : core.mode !== "ready"
                              ? t("Preview")
                              : undefined,
                        onClick: () => openSettingsModal("security"),
                      },
                    ] satisfies StatusDotItem[]
                  }
                />
                <div className="shell-footer-slot" ref={setLeftEl} />
              </div>
              <div className="shell-footer-right">
                <div className="shell-footer-slot" ref={setRightEl} />
                <ShellFooterVersion />
              </div>
            </footer>
          )}
        </div>
      </div>
      <LocalizedErrorBoundary key="err-dialogs">
        <WorkspaceDialogs />
      </LocalizedErrorBoundary>
      <NotificationViewport />
      <WorkspaceToast />
    </>
  );
}

function LocalizedErrorBoundary({ children }: { children: ReactNode }) {
  const { t } = useUI();
  return (
    <ErrorBoundary
      title={t("Something went wrong")}
      reloadLabel={t("Reload")}
      retryLabel={t("Try again")}
    >
      {children}
    </ErrorBoundary>
  );
}

export default function App() {
  return (
    <UIProvider>
      <LocalizedErrorBoundary>
        <CoreProvider>
          <WorkspaceProvider>
            <CoreGate>
              <WorkspaceTelemetryProvider>
                <WorkspaceShell />
              </WorkspaceTelemetryProvider>
            </CoreGate>
          </WorkspaceProvider>
        </CoreProvider>
      </LocalizedErrorBoundary>
    </UIProvider>
  );
}
