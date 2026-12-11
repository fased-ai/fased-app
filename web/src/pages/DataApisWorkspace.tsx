import "../components/settings-modal.css";
import "./HubWorkspaces.css";
import { Suspense, useEffect, useRef } from "react";
import { lazyWithRetry } from "../lib/chunk-recovery";
import { Database, Plug, Wallet } from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import {
  DataPluginsPanel,
  type DataHubSubTab,
} from "../components/DataPluginsPanel";
import { ServiceQuotasSection } from "../components/ServiceQuotasSection";

const AIConnectionSettings = lazyWithRetry(() =>
  import("./AIConnection").then((m) => ({ default: m.AIConnectionSettings })),
);

export type DataApisTab = "ai" | DataHubSubTab;

const DATA_TABS: readonly { id: DataApisTab; label: string }[] = [
  { id: "ai", label: "AI Providers" },
  { id: "exchanges", label: "Exchanges & Feeds" },
  { id: "macro", label: "Macro & News" },
  { id: "solana", label: "Solana & On-Chain" },
  { id: "custom", label: "Custom CSV" },
  { id: "quotas", label: "Quotas" },
];

function resolveDataTab(rawTab: string): DataApisTab {
  switch (rawTab) {
    case "ai":
    case "providers":
      return "ai";
    case "exchanges":
    case "macro":
    case "solana":
    case "custom":
    case "quotas":
      return rawTab;
    default:
      return "ai";
  }
}

export function DataApisWorkspace() {
  const { t } = useUI();
  const { core, tab, navigate, openSettingsModal } = useWorkspace();
  const activeTab = resolveDataTab(tab);
  const bodyRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (bodyRef.current) bodyRef.current.scrollTop = 0;
  }, [activeTab]);

  if (core.mode !== "ready") {
    return (
      <section
        className="wt-pane-shell hub-shell"
        aria-label={t("Data & APIs")}
      >
        <div className="hub-disconnected">
          <h1>{t("Data & APIs")}</h1>
          <button
            type="button"
            className="wt-btn-rose-sm"
            onClick={() => openSettingsModal("security")}
          >
            {t("Connection")}
          </button>
        </div>
      </section>
    );
  }

  return (
    <section
      className="wt-pane-shell hub-shell"
      aria-label={t("Data & APIs")}
      data-testid="data-apis-hub"
    >
      <h1 className="sr-only">{t("Data & APIs")}</h1>

      <header className="wt-subbar">
        <div className="wt-subbar-left">
          <div
            className="hub-subbar-tabs"
            role="tablist"
            aria-label={t("Data & APIs")}
          >
            {DATA_TABS.map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                data-testid={`data-hub-tab-${item.id}`}
                aria-selected={activeTab === item.id}
                className={`hub-subbar-tab${activeTab === item.id ? " is-active" : ""}`}
                onClick={() => navigate(`data/${item.id}`)}
              >
                {item.id === "ai" ? (
                  <Plug size={13} aria-hidden="true" />
                ) : item.id === "exchanges" ? (
                  <Database size={13} aria-hidden="true" />
                ) : null}
                <span>{t(item.label)}</span>
              </button>
            ))}
          </div>
        </div>
        <div className="wt-subbar-actions">
          <button
            type="button"
            className="wt-btn-soft"
            onClick={() => navigate("wallets/usage")}
          >
            <Wallet size={13} aria-hidden="true" />
            <span>{t("Usage & APIs")}</span>
          </button>
        </div>
      </header>

      <div ref={bodyRef} className="hub-body">
        <div className="hub-container">
          {activeTab === "ai" ? (
            <Suspense fallback={<p role="status">{t("Loading")}</p>}>
              <AIConnectionSettings embedded />
              <ServiceQuotasSection core={core} category="ai_provider" t={t} />
            </Suspense>
          ) : (
            <>
              <DataPluginsPanel
                controlledSubTab={activeTab}
                hideSubTabs
                onOpenWalletsUsage={() => navigate("wallets/usage")}
                onOpenAIProviders={() => navigate("data/ai")}
              />
              {activeTab === "quotas" && (
                <ServiceQuotasSection
                  core={core}
                  category="ai_provider"
                  t={t}
                />
              )}
            </>
          )}
        </div>
      </div>

      <WorkspaceTelemetry
        left={
          <span className="wt-tbar-item">
            {t("Data & APIs")} ·{" "}
            {t(
              DATA_TABS.find((i) => i.id === activeTab)?.label ??
                "AI Providers",
            )}
          </span>
        }
        right={
          <button
            type="button"
            className="wt-tbar-btn"
            onClick={() => navigate("wallets/usage")}
          >
            {t("Wallets")} · {t("Usage & APIs")}
          </button>
        }
      />
    </section>
  );
}
