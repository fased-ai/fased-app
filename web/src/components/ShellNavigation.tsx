import { memo, useEffect, useRef, useState } from "react";
import {
  Bell,
  BookOpen,
  Bot,
  CandlestickChart,
  ChevronDown,
  Clock3,
  Database,
  LayoutDashboard,
  LockKeyhole,
  LogOut,
  Menu,
  MessageSquare,
  Newspaper,
  Pickaxe,
  Settings2,
  Wallet,
  Zap,
} from "../icons";
import logo from "../assets/fased-logo.svg";
import logoLight from "../assets/fased-logo-light.svg";
import { NotificationInboxPopover } from "./NotificationInboxPopover";
import { useNotifications, useWorkspace } from "../workspace";
import { useUI } from "../ui-preferences";

export const shellPages = [
  { name: "Mine", path: "mine", icon: Pickaxe },
  { name: "Trade", path: "trade", icon: CandlestickChart },
  { name: "Tasks", path: "tasks", icon: Clock3 },
  { name: "News", path: "news", icon: Newspaper },
  { name: "Chat", path: "chat", icon: MessageSquare },
] as const;

// Decoupled full-screen hubs surfaced in the top-bar `More` dropdown (and mobile menu).
export const shellMorePages = [
  {
    name: "Strategies",
    path: "strategies",
    matchPrefix: "strategies",
    icon: Zap,
  },
  {
    name: "Journal",
    path: "journal",
    matchPrefix: "journal",
    icon: BookOpen,
  },
  {
    name: "Data & APIs",
    path: "data/ai",
    matchPrefix: "data",
    icon: Database,
  },
  {
    name: "Notifications",
    path: "notifications/inbox",
    matchPrefix: "notifications",
    icon: Bell,
  },
  {
    name: "Agents",
    path: "chat/agents",
    matchPrefix: "chat/agents",
    icon: Bot,
  },
] as const;

export function visibleShellPaths(
  _coreMode?: string,
  _capabilities?:
    { walletSigner?: boolean; financialExecution?: boolean } | null | undefined,
  _hasWENMining = false,
) {
  return [...shellPages];
}

export function isMorePageActive(
  route: string,
  item: { matchPrefix: string },
): boolean {
  return route === item.matchPrefix || route.startsWith(`${item.matchPrefix}/`);
}

function isRouteActive(route: string, path: string): boolean {
  if (route === path) return true;
  if (path === "mine" && route.startsWith("mine/")) return true;
  if (path === "trade" && route.startsWith("trade/")) return true;
  if (
    path === "chat" &&
    route.startsWith("chat/") &&
    !route.startsWith("chat/agents")
  ) {
    return true;
  }
  return false;
}

export function formatAutoLockCountdown(remSec: number): string {
  const s = Math.max(0, Math.floor(remSec));
  if (s >= 3600) {
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    return `${h}h${m}m`;
  }
  if (s >= 300) {
    return `${Math.ceil(s / 60)}m`;
  }
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${m}:${String(rem).padStart(2, "0")}`;
}

export function nextAutoLockTickMs(remSec: number): number {
  const rem = Math.max(0, Math.floor(remSec));
  if (rem <= 0) return 10_000;
  if (rem <= 300) return 1_000;
  return Math.min(60_000, Math.max(1_000, (rem - 300) * 1000));
}

export const ShellAutoLockBadge = memo(function ShellAutoLockBadge() {
  const { core, openSettingsModal } = useWorkspace();
  const { t } = useUI();
  const autoLockMinutes = core.sessionAutoLockMinutes;
  const computeRemaining = () =>
    core.mode === "ready" && autoLockMinutes > 0
      ? Math.max(
          0,
          autoLockMinutes * 60 -
            Math.floor((Date.now() - core.getSessionLastActivityMs()) / 1000),
        )
      : null;

  const [autoLockRemainingSec, setAutoLockRemainingSec] = useState<
    number | null
  >(computeRemaining);
  const autoLockCheckRef = useRef(0);

  useEffect(() => {
    if (core.mode !== "ready" || autoLockMinutes <= 0) {
      setAutoLockRemainingSec(null);
      return;
    }
    let cancelled = false;
    let timerId: number | undefined;

    const scheduleNext = () => {
      if (cancelled) return;
      if (
        typeof document !== "undefined" &&
        document.visibilityState === "hidden"
      ) {
        return;
      }
      const rem = Math.max(
        0,
        autoLockMinutes * 60 -
          Math.floor((Date.now() - core.getSessionLastActivityMs()) / 1000),
      );
      setAutoLockRemainingSec((prev) => (prev === rem ? prev : rem));
      if (rem === 0) {
        const now = Date.now();
        if (now - autoLockCheckRef.current >= 10_000) {
          autoLockCheckRef.current = now;
          void core.refreshSession().catch(() => {});
        }
      }
      timerId = window.setTimeout(scheduleNext, nextAutoLockTickMs(rem));
    };

    const onVisibilityChange = () => {
      if (cancelled) return;
      if (timerId !== undefined) {
        window.clearTimeout(timerId);
        timerId = undefined;
      }
      if (
        typeof document === "undefined" ||
        document.visibilityState !== "hidden"
      ) {
        scheduleNext();
      }
    };

    scheduleNext();
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    return () => {
      cancelled = true;
      if (timerId !== undefined) window.clearTimeout(timerId);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [core, core.mode, core.refreshSession, autoLockMinutes]);

  if (core.mode !== "ready") return null;

  const tooltip =
    autoLockMinutes === 0
      ? t("Session auto-lock: Never")
      : `${t("Session Auto-Lock")}: ${formatAutoLockCountdown(autoLockRemainingSec ?? autoLockMinutes * 60)}`;

  return (
    <button
      type="button"
      className={`shell-autolock${
        autoLockRemainingSec !== null && autoLockRemainingSec <= 300
          ? " is-expiring"
          : ""
      }`}
      aria-label={tooltip}
      data-tooltip={tooltip}
      onClick={() => openSettingsModal("security")}
    >
      <LockKeyhole size={12} aria-hidden="true" />
      {autoLockRemainingSec !== null && (
        <span className="shell-autolock-text">
          {formatAutoLockCountdown(autoLockRemainingSec)}
        </span>
      )}
    </button>
  );
});

const ShellMoreUnreadBadge = memo(function ShellMoreUnreadBadge() {
  const { unread } = useNotifications();
  if (unread <= 0) return null;
  return (
    <span className="shell-more-badge">{unread > 99 ? "99+" : unread}</span>
  );
});

const ShellMobileNotificationsButton = memo(
  function ShellMobileNotificationsButton({
    name,
    Icon,
    onCloseMenu,
  }: {
    name: string;
    Icon: typeof Bell;
    onCloseMenu: () => void;
  }) {
    const { unread, setNoticesOpen } = useNotifications();
    const { t } = useUI();
    return (
      <button
        type="button"
        aria-label={`${t("Notifications")}, ${unread} ${t("unread")}`}
        onClick={() => {
          onCloseMenu();
          setNoticesOpen(true);
        }}
      >
        <Icon size={17} aria-hidden="true" />
        <span>{t(name)}</span>
        {unread > 0 && (
          <span className="shell-more-badge" aria-hidden="true">
            {unread > 99 ? "99+" : unread}
          </span>
        )}
      </button>
    );
  },
);

const ShellNotificationsBell = memo(function ShellNotificationsBell() {
  const { unread, setNoticesOpen } = useNotifications();
  const { t } = useUI();
  const label = `${t("Notifications")}, ${unread} ${t("unread")}`;
  return (
    <span className="shell-desktop-utility" data-notices-toggle="1">
      <button
        type="button"
        className="shell-icon"
        aria-label={label}
        data-tooltip={label}
        onClick={() => setNoticesOpen((prev) => !prev)}
      >
        <Bell size={17} aria-hidden="true" />
      </button>
      {unread > 0 && (
        <span
          className="shell-unread"
          aria-label={`${unread} ${t("unread")}`}
        />
      )}
    </span>
  );
});

export function ShellNavigation(_props: { online?: boolean }) {
  const { core, route, navigate, setNoticesOpen, openSettingsModal } =
    useWorkspace();
  const { t } = useUI();
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const menuButton = useRef<HTMLButtonElement>(null);
  const menuBox = useRef<HTMLDivElement>(null);
  const moreButton = useRef<HTMLButtonElement>(null);
  const moreBox = useRef<HTMLDivElement>(null);

  const moreActive = shellMorePages.some((p) => isMorePageActive(route, p));

  useEffect(() => {
    setMobileMenuOpen(false);
    setMoreMenuOpen(false);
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

  useEffect(() => {
    if (!moreMenuOpen) return;
    const pointer = (e: PointerEvent) => {
      if (!moreBox.current?.contains(e.target as Node)) setMoreMenuOpen(false);
    };
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMoreMenuOpen(false);
        moreButton.current?.focus();
      }
    };
    document.addEventListener("pointerdown", pointer);
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("pointerdown", pointer);
      document.removeEventListener("keydown", key);
    };
  }, [moreMenuOpen]);

  function closeMobileMenu() {
    setMobileMenuOpen(false);
    if (mobileMenuOpen) menuButton.current?.focus();
  }

  function closeMoreMenu() {
    setMoreMenuOpen(false);
  }

  const utility = (name: string, Icon: typeof Bell, action: () => void) => (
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

  return (
    <header className="shell-header">
      <a className="shell-brand" href="#overview" aria-label="Fased">
        <img
          src={logo}
          alt=""
          width="24"
          height="24"
          className="brand-mark-dark"
        />
        <img
          src={logoLight}
          alt=""
          width="24"
          height="24"
          className="brand-mark-light"
        />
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

        <div ref={moreBox} className="shell-more-wrap">
          <button
            type="button"
            ref={moreButton}
            aria-expanded={moreMenuOpen}
            aria-controls="shell-more-menu"
            className="shell-more-toggle"
            data-active={moreActive}
            onClick={() => {
              setNoticesOpen(false);
              setMoreMenuOpen((v) => !v);
            }}
          >
            <span>{t("More")}</span>
            <ChevronDown
              size={14}
              className="shell-more-chevron"
              aria-hidden="true"
            />
          </button>
          {moreMenuOpen && (
            <div
              id="shell-more-menu"
              className="shell-more"
              role="region"
              aria-label={t("More")}
            >
              {shellMorePages.map((p) => {
                const active = isMorePageActive(route, p);
                return (
                  <a
                    key={p.path}
                    href={`#${p.path}`}
                    aria-current={active ? "page" : undefined}
                    onClick={closeMoreMenu}
                  >
                    <p.icon size={16} aria-hidden="true" />
                    <span>{t(p.name)}</span>
                    {p.matchPrefix === "notifications" && (
                      <ShellMoreUnreadBadge />
                    )}
                  </a>
                );
              })}
            </div>
          )}
        </div>

        <div ref={menuBox} className="shell-mobile-menu-wrap">
          <button
            type="button"
            ref={menuButton}
            aria-expanded={mobileMenuOpen}
            aria-controls="shell-mobile-menu"
            aria-label={t("Menu")}
            className="shell-icon shell-mobile-menu-toggle"
            data-active={
              shellPages.some((p) => isRouteActive(route, p.path)) || moreActive
            }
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
              <a
                href="#overview"
                aria-current={route === "overview" ? "page" : undefined}
                onClick={closeMobileMenu}
              >
                <LayoutDashboard size={17} aria-hidden="true" />
                <span>{t("Dashboard")}</span>
              </a>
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
              <a
                href="#wallets/overview"
                aria-current={route.startsWith("wallets/") ? "page" : undefined}
                onClick={closeMobileMenu}
              >
                <Wallet size={17} aria-hidden="true" />
                <span>{t("Wallets")}</span>
              </a>
              {shellMorePages.map((p) => {
                if (p.matchPrefix === "notifications") {
                  return (
                    <ShellMobileNotificationsButton
                      key={p.path}
                      name={p.name}
                      Icon={p.icon}
                      onCloseMenu={closeMobileMenu}
                    />
                  );
                }
                const active = isMorePageActive(route, p);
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
              {core.mode === "ready" && (
                <>
                  <hr />
                  {core.passwordAvailable && (
                    <button
                      type="button"
                      onClick={() => {
                        closeMobileMenu();
                        void core.lockNow().catch(() => {});
                      }}
                    >
                      <LockKeyhole size={17} aria-hidden="true" />
                      <span>{t("Lock now")}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={core.saving}
                    onClick={() => {
                      closeMobileMenu();
                      void core.logout();
                    }}
                  >
                    <LogOut size={17} aria-hidden="true" />
                    <span>{t("Sign out")}</span>
                  </button>
                </>
              )}
            </nav>
          )}
        </div>
      </nav>

      <div className="shell-tools">
        {(core.mode !== "ready" || core.aiFixture) && (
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

        <ShellNotificationsBell />

        <ShellAutoLockBadge />

        {utility("Settings", Settings2, () => openSettingsModal("general"))}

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
      <NotificationInboxPopover />
    </header>
  );
}
