import {
  lazy,
  Suspense,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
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
import { ErrorBoundary } from "./components/ErrorBoundary";
import {
  WorkspaceTelemetryProvider,
  useWorkspaceTelemetrySlots,
} from "./components/WorkspaceTelemetry";

const Overview = lazy(() =>
  import("./pages/Overview").then((m) => ({ default: m.Overview })),
);

const Wallets = lazy(() =>
  import("./pages/Wallets").then((m) => ({ default: m.Wallets })),
);
const TradeWorkspace = lazy(() =>
  import("./pages/TradeWorkspace").then((m) => ({
    default: m.TradeWorkspace,
  })),
);
const NewsWorkspace = lazy(() =>
  import("./pages/NewsWorkspace").then((m) => ({
    default: m.NewsWorkspace,
  })),
);
const TasksWorkspace = lazy(() =>
  import("./pages/TasksWorkspace").then((m) => ({
    default: m.TasksWorkspace,
  })),
);
const MineWorkspace = lazy(() =>
  import("./pages/MineWorkspace").then((m) => ({
    default: m.MineWorkspace,
  })),
);
const ChatWorkspace = lazy(() =>
  import("./components/chat/ChatWorkspace").then((m) => ({
    default: m.ChatWorkspace,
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
  const { t, resolvedTheme } = useUI();
  const { core, section, openSettingsModal, pushNotification } = useWorkspace();
  const { setLeftEl, setRightEl } = useWorkspaceTelemetrySlots();
  const [online, setOnline] = useState(
    typeof navigator === "undefined" ? true : navigator.onLine !== false,
  );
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
      tasks: t("Tasks"),
      news: t("News"),
      chat: t("Chat"),
      agents: t("Chat"),
      wallets: t("Wallets"),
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
      <div className="workspace-shell" data-theme-mode={resolvedTheme}>
        <ShellNavigation online={online} />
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
                      onClick: () => openSettingsModal("instance"),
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
