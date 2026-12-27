import { useCallback, useEffect, useRef, useState } from "react";
export type DataTarget = {
  connectionRef: string;
  model: string;
  purpose: "chat" | "governor" | "probe";
  context?: {
    message: string;
    historyCount: number;
    toolsEnabled: boolean;
    bars?: string;
    chart?: boolean;
  };
};
export type SettingsTab =
  | "general"
  | "shortcuts"
  | "security"
  | "permissions"
  | "updates"
  | "diagnostics";

export function settingsTabFromHash(rawHash: string): SettingsTab | null {
  const clean = rawHash.replace(/^#/, "").split("?")[0] ?? "";
  switch (clean) {
    case "settings":
    case "settings/general":
      return "general";
    case "settings/shortcuts":
      return "shortcuts";
    case "wallets/permissions":
    case "settings/permissions":
      return "permissions";
    case "wallets/security":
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
export function workspaceRoute(hash: string) {
  const rawHash = hash.replace(/^#/, "");
  const raw = rawHash.split("?")[0] ?? "";
  if (!raw || settingsTabFromHash(raw) !== null) return "overview";
  const aliases: Record<string, string> = {
    dashboard: "overview",
    providers: "data/ai",
    "settings/providers": "data/ai",
    data: "data/ai",
    "data/custom": "data/storage",
    "data/quotas": "data/exchanges",
    "settings/data": "data/exchanges",
    notifications: "notifications/inbox",
    "settings/notifications": "notifications/rules",
    agents: "chat/agents",
    "agents/settings": "chat/agents",
    "settings/agents": "chat/agents",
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
    worldmap: "news",
    predictions: "news/predictions",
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
    "trade/intel": "news/calendar",
    quantlab: "strategies",
    desk: "trade",
    hub: "overview",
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
  return /^(overview|mine(\/(assets|strategies|portfolio|stake))?|trade|strategies(\/indicators)?|journal|tasks|news(\/(wire|calendar|predictions|map|intel|macro|pulse|study))?|chat(\/agents)?|data(\/(ai|exchanges|macro|solana|storage|custom|quotas))?|notifications(\/(inbox|rules|telegram|webhooks))?|wallets\/(overview|accounts|activity|solana|evm|api|watch|usage))$/.test(
    route,
  )
    ? route
    : "overview";
}
export function useWorkspaceRoute() {
  const [route, setRoute] = useState(() =>
    workspaceRoute(window.location.hash),
  );
  const routeRef = useRef(route);
  routeRef.current = route;
  const [settingsModalTab, setSettingsModalTab] = useState<SettingsTab | null>(
    () => settingsTabFromHash(window.location.hash),
  );
  const [permissionAccount, setPermissionAccount] = useState<DataTarget>();
  const openSettingsModal = useCallback(
    (tab: SettingsTab = "general", account?: DataTarget) => {
      setPermissionAccount(tab === "permissions" ? account : undefined);
      setSettingsModalTab(tab);
    },
    [],
  );
  const closeSettingsModal = useCallback(() => {
    setPermissionAccount(undefined);
    setSettingsModalTab(null);
    if (settingsTabFromHash(window.location.hash) !== null) {
      window.history.replaceState(
        window.history.state,
        "",
        `#${routeRef.current}`,
      );
    }
  }, []);
  const navigate = useCallback((path: string) => {
    setPermissionAccount(undefined);
    const modalTab = settingsTabFromHash(path);
    if (modalTab) {
      setSettingsModalTab(modalTab);
      return;
    }
    setSettingsModalTab(null);
    window.location.hash = path;
  }, []);
  const [section, tab = "overview"] = route.split("/");
  useEffect(() => {
    const fn = () => {
      setPermissionAccount(undefined);
      const modalTab = settingsTabFromHash(window.location.hash);
      if (modalTab) {
        setSettingsModalTab(modalTab);
        return;
      }
      const next = workspaceRoute(window.location.hash);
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

  return {
    route,
    routeRef,
    section,
    tab,
    navigate,
    openSettingsModal,
    closeSettingsModal,
    settingsModalTab,
    permissionAccount,
  };
}
