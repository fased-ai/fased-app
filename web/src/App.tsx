import { lazy, Suspense, useEffect, useState, type ReactNode } from "react";
import { ShellFooterVersion } from "./components/ShellFooterVersion";
import { ShellNavigation } from "./components/ShellNavigation";
import { UIProvider, useUI } from "./ui-preferences";
import { Check, X } from "./icons";
import { useWorkspace, WorkspaceProvider } from "./workspace";
import { WorkspaceDialogs } from "./components/WorkspaceDialogs";
import { Overview } from "./pages/Overview";
import { CoreProvider } from "./core";
import { CoreGate } from "./components/CoreGate";
import { ErrorBoundary } from "./components/ErrorBoundary";

const Wallets = lazy(() =>
  import("./pages/Wallets").then((m) => ({ default: m.Wallets })),
);
const LocalAgents = lazy(() =>
  import("./pages/LocalAgents").then((m) => ({ default: m.LocalAgents })),
);
const Terminals = lazy(() =>
  import("./pages/Terminals").then((m) => ({ default: m.Terminals })),
);
const Agents = lazy(() =>
  import("./pages/Agents").then((m) => ({ default: m.Agents })),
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

function WorkspaceShell() {
  const { t, resolvedTheme } = useUI();
  const { core, storageError, toast, setToast, section } = useWorkspace();
  const [agentsMounted, setAgentsMounted] = useState(section === "agents");
  const [online, setOnline] = useState(
    typeof navigator === "undefined" ? true : navigator.onLine !== false,
  );
  useEffect(() => {
    if (section === "agents") setAgentsMounted(true);
  }, [section]);
  useEffect(() => {
    const onOnline = () => setOnline(true);
    const onOffline = () => setOnline(false);
    window.addEventListener("online", onOnline);
    window.addEventListener("offline", onOffline);
    return () => {
      window.removeEventListener("online", onOnline);
      window.removeEventListener("offline", onOffline);
    };
  }, []);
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
      terminals: t("Terminals"),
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
          {storageError && (
            <div className="storage-warning" role="alert">
              {t(
                "Browser storage is unavailable. Changes last only until this page is closed.",
              )}
            </div>
          )}
          <main id="main-content" tabIndex={-1} className="main-content">
            {core.mode === "ready" && agentsMounted && (
              <div className="agent-page" hidden={section !== "agents"}>
                <Suspense fallback={<p role="status">{t("Loading")}</p>}>
                  <LocalAgents />
                </Suspense>
              </div>
            )}
            {section === "overview" ? (
              <Overview />
            ) : section === "mine" ? (
              <Suspense
                key="mine"
                fallback={<p role="status">{t("Loading")}</p>}
              >
                <MineWorkspace />
              </Suspense>
            ) : section === "trade" ? (
              <Suspense
                key="trade"
                fallback={<p role="status">{t("Loading")}</p>}
              >
                <TradeWorkspace />
              </Suspense>
            ) : section === "tasks" ? (
              <Suspense
                key="tasks"
                fallback={<p role="status">{t("Loading")}</p>}
              >
                <TasksWorkspace />
              </Suspense>
            ) : section === "news" ? (
              <Suspense
                key="news"
                fallback={<p role="status">{t("Loading")}</p>}
              >
                <NewsWorkspace />
              </Suspense>
            ) : section === "chat" ? (
              core.mode === "ready" ? (
                <Suspense
                  key="chat"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <ChatWorkspace />
                </Suspense>
              ) : (
                <Suspense
                  key="agents-preview"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <Agents />
                </Suspense>
              )
            ) : section === "wallets" ? (
              <Suspense
                key="wallets"
                fallback={<p role="status">{t("Loading")}</p>}
              >
                <Wallets />
              </Suspense>
            ) : section === "agents" ? (
              core.mode === "ready" ? null : (
                <Suspense
                  key="agents"
                  fallback={<p role="status">{t("Loading")}</p>}
                >
                  <Agents />
                </Suspense>
              )
            ) : section === "terminals" ? (
              <Suspense
                key="terminals"
                fallback={<p role="status">{t("Loading")}</p>}
              >
                <Terminals />
              </Suspense>
            ) : (
              <Overview />
            )}
          </main>
          <footer className="shell-footer" aria-label={t("Status")}>
            <span className="shell-footer-meta">
              <i
                className={`shell-status-dot ${!online ? "is-offline" : core.mode === "ready" ? "is-live" : "is-warn"}`}
                data-ready={online && core.mode === "ready" ? "true" : "false"}
                aria-hidden="true"
              />
              <span>
                {t(
                  !online
                    ? "Offline"
                    : core.mode === "ready"
                      ? "Live"
                      : "Preview",
                )}
              </span>
            </span>
            <ShellFooterVersion />
          </footer>
        </div>
      </div>
      <WorkspaceDialogs />
      {toast && (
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
      )}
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
              <WorkspaceShell />
            </CoreGate>
          </WorkspaceProvider>
        </CoreProvider>
      </LocalizedErrorBoundary>
    </UIProvider>
  );
}
