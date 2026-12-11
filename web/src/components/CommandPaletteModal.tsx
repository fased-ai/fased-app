import { useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  Bell,
  BellOff,
  BookOpen,
  CandlestickChart,
  Clock3,
  LayoutDashboard,
  LockKeyhole,
  MessageSquare,
  Moon,
  Newspaper,
  Pickaxe,
  RefreshCw,
  Search,
  Settings2,
  Sun,
  Wallet,
  Zap,
} from "../icons";
import { useUI } from "../ui-preferences";
import { useNotifications, useWorkspace, type SettingsTab } from "../workspace";
import { Dialog } from "./shared";

interface PaletteItem {
  id: string;
  group: "Workspaces" | "Settings" | "Actions";
  label: string;
  keywords?: string;
  icon: typeof Search;
  shortcut?: string;
  run: () => void;
}

export function CommandPaletteModal() {
  const { t, resolvedTheme, update } = useUI();
  const {
    core,
    navigate,
    openSettingsModal,
    setShortcutsOpen,
    commandPaletteOpen,
    setCommandPaletteOpen,
  } = useWorkspace();
  const { notificationPrefs, updateNotificationPrefs } = useNotifications();
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!commandPaletteOpen) return;
    setQuery("");
    setActiveIndex(0);
    window.requestAnimationFrame(() => inputRef.current?.focus());
  }, [commandPaletteOpen]);

  const items = useMemo<PaletteItem[]>(() => {
    const close = () => setCommandPaletteOpen(false);
    const go = (route: string) => {
      close();
      navigate(route);
    };
    const openSettings = (tab: SettingsTab) => {
      close();
      openSettingsModal(tab);
    };
    const isReady = core.mode === "ready";
    const list: PaletteItem[] = [
      {
        id: "nav-overview",
        group: "Workspaces",
        label: t("Dashboard"),
        keywords: "overview home portfolio",
        icon: LayoutDashboard,
        shortcut: "G D",
        run: () => go("overview"),
      },
      {
        id: "nav-mine",
        group: "Workspaces",
        label: t("Mine"),
        keywords: "wen sat mining round",
        icon: Pickaxe,
        shortcut: "G M",
        run: () => go("mine"),
      },
      {
        id: "nav-trade",
        group: "Workspaces",
        label: t("Trade"),
        keywords: "charts hyperliquid solana perps swap",
        icon: CandlestickChart,
        shortcut: "G T",
        run: () => go("trade"),
      },
      {
        id: "nav-tasks",
        group: "Workspaces",
        label: t("Tasks"),
        keywords: "automation triggers alerts bots",
        icon: Clock3,
        shortcut: "G K",
        run: () => go("tasks"),
      },
      {
        id: "nav-news",
        group: "Workspaces",
        label: t("News"),
        keywords: "intel headlines markets macro",
        icon: Newspaper,
        shortcut: "G N",
        run: () => go("news"),
      },
      {
        id: "nav-chat",
        group: "Workspaces",
        label: t("Chat"),
        keywords: "ai assistant agent",
        icon: MessageSquare,
        shortcut: "G C",
        run: () => go("chat"),
      },
      {
        id: "nav-strategies",
        group: "Workspaces",
        label: t("Strategies & Indicators"),
        keywords: "fasedscript backtest indicators quant lab hub workflows",
        icon: Zap,
        run: () => go("strategies"),
      },
      {
        id: "nav-journal",
        group: "Workspaces",
        label: t("Journal"),
        keywords: "pnl equity calendar lessons csv trades review",
        icon: BookOpen,
        run: () => go("journal"),
      },
      {
        id: "nav-wallets",
        group: "Workspaces",
        label: t("Wallets"),
        keywords: "solana evm hyperliquid api watch rpc",
        icon: Wallet,
        shortcut: "G W",
        run: () => go("wallets/overview"),
      },
      {
        id: "nav-wallets-solana",
        group: "Workspaces",
        label: `${t("Wallets")} · Solana`,
        keywords: "sol custody send swap",
        icon: Wallet,
        run: () => go("wallets/solana"),
      },
      {
        id: "nav-wallets-evm",
        group: "Workspaces",
        label: `${t("Wallets")} · EVM`,
        keywords: "ethereum arbitrum base polygon",
        icon: Wallet,
        run: () => go("wallets/evm"),
      },
      {
        id: "nav-wallets-api",
        group: "Workspaces",
        label: `${t("Wallets")} · Hyperliquid API`,
        keywords: "venue api keys",
        icon: Wallet,
        run: () => go("wallets/api"),
      },
      {
        id: "nav-wallets-watch",
        group: "Workspaces",
        label: `${t("Wallets")} · ${t("Watchlist")}`,
        keywords: "osint investigate bubble map",
        icon: Wallet,
        run: () => go("wallets/watch"),
      },
      {
        id: "set-general",
        group: "Settings",
        label: `${t("Settings")} · ${t("General")}`,
        keywords: "theme language layout font corners",
        icon: Settings2,
        shortcut: ",",
        run: () => openSettings("general"),
      },
      {
        id: "set-shortcuts",
        group: "Settings",
        label: `${t("Settings")} · ${t("Shortcuts")}`,
        keywords: "keyboard keys hotkeys",
        icon: Settings2,
        run: () => openSettings("shortcuts"),
      },
      {
        id: "set-security",
        group: "Settings",
        label: `${t("Settings")} · ${t("Security")}`,
        keywords:
          "password passkey lock sessions devices remote connection pair",
        icon: LockKeyhole,
        run: () => openSettings("security"),
      },
      {
        id: "set-updates",
        group: "Settings",
        label: `${t("Settings")} · ${t("Updates")}`,
        keywords: "release version check upgrade",
        icon: RefreshCw,
        run: () => openSettings("updates"),
      },
    ];

    if (isReady) {
      list.push(
        {
          id: "nav-data-ai",
          group: "Workspaces",
          label: `${t("Data & APIs")} · ${t("AI Providers")}`,
          keywords: "providers openai anthropic gemini xai claude codex",
          icon: Settings2,
          run: () => go("data/ai"),
        },
        {
          id: "nav-data-feeds",
          group: "Workspaces",
          label: `${t("Data & APIs")} · ${t("Exchanges & Feeds")}`,
          keywords: "plugins rpc feeds quotas macro solana csv",
          icon: Settings2,
          run: () => go("data/exchanges"),
        },
        {
          id: "nav-chat-agents",
          group: "Workspaces",
          label: `${t("Chat")} · ${t("Agents")}`,
          keywords: "profiles persona rules memory mcp api keys",
          icon: MessageSquare,
          run: () => go("chat/agents"),
        },
        {
          id: "nav-notifications",
          group: "Workspaces",
          label: t("Notifications"),
          keywords: "inbox telegram webhook alerts dnd sound",
          icon: Bell,
          run: () => go("notifications/inbox"),
        },
        {
          id: "set-system",
          group: "Settings",
          label: `${t("Settings")} · ${t("System")}`,
          keywords: "doctor health backup audit log support bundle mcp",
          icon: Activity,
          run: () => openSettings("diagnostics"),
        },
        {
          id: "act-doctor",
          group: "Actions",
          label: t("Run system health check"),
          keywords: "doctor sqlite signer disk audit",
          icon: Activity,
          run: () => openSettings("diagnostics"),
        },
      );
      if (core.passwordAvailable) {
        list.push({
          id: "act-lock",
          group: "Actions",
          label: t("Lock now"),
          keywords: "lock session security sign out",
          icon: LockKeyhole,
          run: () => {
            close();
            void core.lockNow().catch(() => {});
          },
        });
      }
      list.push({
        id: "act-dnd",
        group: "Actions",
        label: notificationPrefs.dnd
          ? t("Resume notifications")
          : t("Do not disturb"),
        keywords: "mute silence alerts",
        icon: BellOff,
        run: () => {
          close();
          void updateNotificationPrefs({
            ...notificationPrefs,
            dnd: !notificationPrefs.dnd,
          });
        },
      });
    }

    list.push(
      {
        id: "act-theme",
        group: "Actions",
        label:
          resolvedTheme === "dark"
            ? t("Switch to light theme")
            : t("Switch to dark theme"),
        keywords: "appearance color mode",
        icon: resolvedTheme === "dark" ? Sun : Moon,
        run: () => {
          close();
          update({ theme: resolvedTheme === "dark" ? "light" : "dark" });
        },
      },
      {
        id: "act-shortcuts",
        group: "Actions",
        label: t("Keyboard shortcuts"),
        keywords: "keys hotkeys help",
        icon: Settings2,
        shortcut: "?",
        run: () => {
          close();
          setShortcutsOpen(true);
        },
      },
    );
    return list;
  }, [
    core,
    navigate,
    openSettingsModal,
    setCommandPaletteOpen,
    setShortcutsOpen,
    notificationPrefs,
    updateNotificationPrefs,
    resolvedTheme,
    update,
    t,
  ]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(
      (item) =>
        item.label.toLowerCase().includes(q) ||
        (item.keywords && item.keywords.toLowerCase().includes(q)),
    );
  }, [items, query]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  if (!commandPaletteOpen) return null;

  return (
    <Dialog
      title={t("Quick jump")}
      className="cmd-palette-modal"
      onClose={() => setCommandPaletteOpen(false)}
    >
      <div className="cmd-palette-body" data-testid="command-palette-modal">
        <div className="cmd-palette-search">
          <Search size={14} aria-hidden="true" />
          <input
            ref={inputRef}
            type="search"
            value={query}
            aria-label={t("Jump to workspace, setting, or action")}
            placeholder={t("Jump to workspace, setting, or action…")}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                setActiveIndex((i) =>
                  filtered.length ? (i + 1) % filtered.length : 0,
                );
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setActiveIndex((i) =>
                  filtered.length
                    ? (i - 1 + filtered.length) % filtered.length
                    : 0,
                );
              } else if (e.key === "Enter" && filtered[activeIndex]) {
                e.preventDefault();
                filtered[activeIndex].run();
              }
            }}
          />
        </div>
        <div className="cmd-palette-list" role="listbox">
          {filtered.length === 0 ? (
            <p className="cmd-palette-empty">{t("No matching commands.")}</p>
          ) : (
            filtered.map((item, idx) => (
              <button
                key={item.id}
                type="button"
                role="option"
                aria-selected={idx === activeIndex}
                className={`cmd-palette-row${idx === activeIndex ? " is-active" : ""}`}
                onMouseEnter={() => setActiveIndex(idx)}
                onClick={item.run}
              >
                <item.icon size={14} aria-hidden="true" />
                <span className="cmd-palette-label">{item.label}</span>
                {item.shortcut && (
                  <kbd className="cmd-palette-kbd">{item.shortcut}</kbd>
                )}
              </button>
            ))
          )}
        </div>
      </div>
    </Dialog>
  );
}
