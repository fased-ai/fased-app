import { useEffect, useRef, useState } from "react";
import {
  Bell,
  CandlestickChart,
  Clock3,
  LogOut,
  Menu,
  MessageSquare,
  Monitor,
  Moon,
  Newspaper,
  Pickaxe,
  Server,
  Settings2,
  Sun,
  Wallet,
} from "../icons";
import logo from "../assets/fased-logo.svg";
import { useWorkspace } from "../workspace";
import { useUI } from "../ui-preferences";

export const shellPages = [
  { name: "Mine", path: "mine", icon: Pickaxe },
  { name: "Trade", path: "trade", icon: CandlestickChart },
  { name: "Tasks", path: "tasks", icon: Clock3 },
  { name: "News", path: "intel", icon: Newspaper },
  { name: "Chat", path: "agents/chat", icon: MessageSquare },
] as const;

export function visibleShellPaths(
  _coreMode?: string,
  _capabilities?:
    { walletSigner?: boolean; financialExecution?: boolean } | null | undefined,
  _hasWENMining = false,
) {
  return [...shellPages];
}

function isRouteActive(route: string, path: string): boolean {
  if (route === path) return true;
  if (path === "mine" && route.startsWith("mine/")) return true;
  if (path === "trade" && (route.startsWith("lab") || route === "trade"))
    return true;
  return false;
}

export function ShellNavigation({ online = true }: { online?: boolean }) {
  const {
    core,
    agents,
    route,
    navigate,
    unread,
    setNoticesOpen,
    openSettingsModal,
  } = useWorkspace();
  const { resolvedTheme, update, t } = useUI();
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const menuButton = useRef<HTMLButtonElement>(null);
  const menuBox = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setMobileMenuOpen(false);
  }, [route]);

  useEffect(() => {
    if (!mobileMenuOpen) return;
    const pointer = (e: PointerEvent) => {
      if (!menuBox.current?.contains(e.target as Node))
        setMobileMenuOpen(false);
    };
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMobileMenuOpen(false);
        menuButton.current?.focus();
      }
    };
    document.addEventListener("pointerdown", pointer);
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("pointerdown", pointer);
      document.removeEventListener("keydown", key);
    };
  }, [mobileMenuOpen]);

  function closeMobileMenu() {
    setMobileMenuOpen(false);
    if (mobileMenuOpen) menuButton.current?.focus();
  }

  const utility = (name: string, Icon: typeof Sun, action: () => void) => (
    <button
      type="button"
      className="shell-icon"
      aria-label={t(name)}
      data-tooltip={t(name)}
      onClick={action}
    >
      <Icon size={17} aria-hidden="true" />
    </button>
  );

  const isLive = online && core.mode === "ready";
  const isOffline = !online || core.mode === "error";
  const locationKind = core.connection?.location ?? "preview";
  const statusTooltip = !online
    ? t("Offline")
    : core.mode === "ready"
      ? `${t(locationKind === "remote" ? "Remote" : "Local")} · ${t("Live")}`
      : t("Preview");

  return (
    <header className="shell-header">
      <a className="shell-brand" href="#overview" aria-label="Fased">
        <img src={logo} alt="" width="24" height="24" />
        Fased
      </a>

      <nav className="shell-top-nav" aria-label={t("Main navigation")}>
        {shellPages.map((p) => {
          const active = isRouteActive(route, p.path);
          return (
            <a
              key={p.path}
              href={`#${p.path}`}
              aria-current={active ? "page" : undefined}
              className="shell-nav-link"
            >
              {t(p.name)}
            </a>
          );
        })}

        <div ref={menuBox} className="shell-mobile-menu-wrap">
          <button
            type="button"
            ref={menuButton}
            aria-expanded={mobileMenuOpen}
            aria-controls="shell-mobile-menu"
            aria-label={t("Menu")}
            className="shell-icon shell-mobile-menu-toggle"
            data-active={shellPages.some((p) => isRouteActive(route, p.path))}
            onClick={() => setMobileMenuOpen((v) => !v)}
          >
            <Menu size={18} aria-hidden="true" />
          </button>
          {mobileMenuOpen && (
            <nav
              id="shell-mobile-menu"
              className="shell-more"
              aria-label={t("Main navigation")}
            >
              {shellPages.map((p) => {
                const active = isRouteActive(route, p.path);
                return (
                  <a
                    key={p.path}
                    href={`#${p.path}`}
                    aria-current={active ? "page" : undefined}
                    onClick={closeMobileMenu}
                  >
                    <p.icon size={17} aria-hidden="true" />
                    <span>{t(p.name)}</span>
                  </a>
                );
              })}
              <hr />
              <a href="#wallets/overview" onClick={closeMobileMenu}>
                <Wallet size={17} aria-hidden="true" />
                <span>{t("Wallets")}</span>
              </a>
              <button
                type="button"
                onClick={() => {
                  closeMobileMenu();
                  setNoticesOpen(true);
                }}
              >
                <Bell size={17} aria-hidden="true" />
                <span>{`${t("Notifications")}, ${unread} ${t("unread")}`}</span>
              </button>
              <button
                type="button"
                onClick={() => {
                  closeMobileMenu();
                  openSettingsModal("general");
                }}
              >
                <Settings2 size={17} aria-hidden="true" />
                <span>{t("Settings")}</span>
              </button>
            </nav>
          )}
        </div>
      </nav>

      <div className="shell-tools">
        {(core.mode !== "ready" || agents.view?.aiFixtureAvailable) && (
          <span className="shell-demo">{t("Demo")}</span>
        )}

        <span className="shell-desktop-utility">
          <button
            type="button"
            className="shell-icon shell-wallets-pill"
            data-active={route.startsWith("wallets/")}
            aria-current={route.startsWith("wallets/") ? "page" : undefined}
            aria-label={t("Wallets")}
            data-tooltip={t("Wallets")}
            onClick={() => navigate("wallets/overview")}
          >
            <Wallet size={17} aria-hidden="true" />
          </button>
        </span>

        <span className="shell-desktop-utility">
          {utility(
            `${t("Notifications")}, ${unread} ${t("unread")}`,
            Bell,
            () => setNoticesOpen(true),
          )}
          {unread > 0 && (
            <span
              className="shell-unread"
              aria-label={`${unread} ${t("unread")}`}
            />
          )}
        </span>

        {utility(
          resolvedTheme === "dark" ? "Light" : "Dark",
          resolvedTheme === "dark" ? Sun : Moon,
          () => update({ theme: resolvedTheme === "dark" ? "light" : "dark" }),
        )}

        {utility("Settings", Settings2, () => openSettingsModal("general"))}

        <button
          type="button"
          className="shell-instance"
          aria-label={t("Instance location")}
          data-tooltip={statusTooltip}
          data-location={locationKind}
          data-status={isOffline ? "offline" : isLive ? "live" : "preview"}
          onClick={() => openSettingsModal("instance")}
        >
          <span
            className={`shell-status-dot ${isOffline ? "is-offline" : isLive ? "is-live" : "is-warn"}`}
            data-ready={isLive ? "true" : "false"}
            aria-hidden="true"
          />
          {locationKind === "remote" ? (
            <Server size={15} aria-hidden="true" />
          ) : (
            <Monitor size={15} aria-hidden="true" />
          )}
        </button>

        {core.mode === "ready" && (
          <button
            type="button"
            className="shell-icon"
            aria-label={t("Sign out")}
            data-tooltip={t("Sign out")}
            disabled={core.saving}
            onClick={() => void core.logout()}
          >
            <LogOut size={16} aria-hidden="true" />
          </button>
        )}
      </div>
    </header>
  );
}
