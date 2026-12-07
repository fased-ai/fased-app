import { useEffect, useMemo, useRef, useState } from "react";
import {
  NOTIFICATION_SOURCES,
  notificationSourceLabel,
  resolveNotificationSource,
  resolveNotificationTone,
} from "../notifications";
import {
  ActionGlyph,
  formatAlertAge,
  resolveAlertVisualMeta,
} from "../notifications-audio";
import { Bell, BellOff, CheckCheck, Settings2, Trash2 } from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { solscanTxUrl } from "./wallets/wallet-helpers";
import type { NotificationSource } from "../automation";

export function NotificationInboxPopover() {
  const { t } = useUI();
  const {
    noticesOpen,
    setNoticesOpen,
    liveNotices,
    unread,
    markAllLiveNoticesRead,
    markLiveNoticeRead,
    clearLiveNotices,
    notificationPrefs,
    updateNotificationPrefs,
    openSettingsModal,
    navigate,
  } = useWorkspace();
  const [filter, setFilter] = useState<"all" | NotificationSource>("all");
  const popRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!noticesOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as HTMLElement | null;
      if (!target) return;
      if (popRef.current?.contains(target)) return;
      if (target.closest("[data-notices-toggle='1']")) return;
      setNoticesOpen(false);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setNoticesOpen(false);
      }
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [noticesOpen, setNoticesOpen]);

  const filtered = useMemo(() => {
    if (filter === "all") return liveNotices;
    return liveNotices.filter(
      (n) => resolveNotificationSource(n.source, n.kind) === filter,
    );
  }, [liveNotices, filter]);

  if (!noticesOpen) return null;

  return (
    <div
      ref={popRef}
      className="f-inbox-popover"
      role="dialog"
      aria-label={t("Notification inbox")}
      data-testid="notification-inbox-popover"
    >
      <div className="f-inbox-head">
        <span className="f-inbox-title-row">
          <strong>{t("Notification inbox")}</strong>
          {unread > 0 && <span className="f-inbox-unread-pill">{unread}</span>}
        </span>
        <div className="f-inbox-head-actions">
          <button
            type="button"
            className="f-icon-btn"
            aria-pressed={notificationPrefs.dnd}
            aria-label={t("Do not disturb")}
            title={
              notificationPrefs.dnd
                ? t("Resume notifications")
                : t("Do not disturb")
            }
            onClick={() =>
              void updateNotificationPrefs({
                ...notificationPrefs,
                dnd: !notificationPrefs.dnd,
              })
            }
          >
            {notificationPrefs.dnd ? (
              <BellOff size={14} aria-hidden="true" />
            ) : (
              <Bell size={14} aria-hidden="true" />
            )}
          </button>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Notification settings")}
            title={t("Notification settings")}
            onClick={() => {
              setNoticesOpen(false);
              openSettingsModal("notifications");
            }}
          >
            <Settings2 size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Mark all read")}
            title={t("Mark all read")}
            disabled={unread === 0}
            onClick={() => {
              void markAllLiveNoticesRead();
            }}
          >
            <CheckCheck size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Clear")}
            title={t("Clear")}
            disabled={liveNotices.length === 0}
            onClick={() => {
              void clearLiveNotices(filter === "all" ? undefined : filter);
            }}
          >
            <Trash2 size={14} aria-hidden="true" />
          </button>
        </div>
      </div>

      <div
        className="f-inbox-tabs"
        role="tablist"
        aria-label={t("Notification filter")}
      >
        <button
          type="button"
          role="tab"
          aria-selected={filter === "all"}
          className={`f-inbox-tab${filter === "all" ? " is-active" : ""}`}
          onClick={() => setFilter("all")}
        >
          {t("All")}
        </button>
        {NOTIFICATION_SOURCES.map((src) => (
          <button
            key={src}
            type="button"
            role="tab"
            aria-selected={filter === src}
            className={`f-inbox-tab${filter === src ? " is-active" : ""}`}
            onClick={() => setFilter(src)}
          >
            {t(notificationSourceLabel(src))}
          </button>
        ))}
      </div>

      <div className="f-inbox-list">
        {filtered.length === 0 ? (
          <p className="f-inbox-empty">{t("No notifications yet.")}</p>
        ) : (
          filtered.map((n) => {
            const src = resolveNotificationSource(n.source, n.kind);
            const tone = resolveNotificationTone(n.tone, n.severity);
            const vis = resolveAlertVisualMeta({
              source: src,
              category: n.category,
              tone,
              title: n.title,
            });
            const atMs =
              n.createdAt > 1e12
                ? n.createdAt
                : Math.max(0, n.createdAt) * 1000;
            return (
              <div
                key={n.id}
                role="button"
                tabIndex={0}
                className={`f-inbox-item${n.read ? " is-read" : ""}`}
                onClick={() => {
                  if (!n.read) void markLiveNoticeRead(n.id);
                  if (n.actionRoute) {
                    navigate(n.actionRoute);
                    setNoticesOpen(false);
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    if (!n.read) void markLiveNoticeRead(n.id);
                    if (n.actionRoute) {
                      navigate(n.actionRoute);
                      setNoticesOpen(false);
                    }
                  }
                }}
              >
                <ActionGlyph kind={vis.icon} tone={vis.tone} size={12} />
                <div className="f-inbox-item-copy">
                  <div className="f-inbox-item-top">
                    <b>{n.title}</b>
                    <span className="f-inbox-item-meta">
                      <span className="f-ntf-source-tag">
                        {t(notificationSourceLabel(src))}
                      </span>
                      <span>{atMs > 0 ? formatAlertAge(atMs) : ""}</span>
                    </span>
                  </div>
                  {n.body && <p className="f-inbox-item-body">{n.body}</p>}
                  {n.txSignature && (
                    <a
                      href={solscanTxUrl(
                        n.txSignature,
                        n.venue === "mainnet" || n.venue === "mainnet-beta"
                          ? "mainnet-beta"
                          : "devnet",
                      )}
                      target="_blank"
                      rel="noreferrer"
                      className="f-ntf-toast-link"
                      onClick={(e) => e.stopPropagation()}
                    >
                      Tx ↗
                    </a>
                  )}
                </div>
                {!n.read && <span className="f-inbox-unread-dot" />}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}
