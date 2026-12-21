import "../components/settings-modal.css";
import "../components/notifications.css";
import "./HubWorkspaces.css";
import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import {
  Bell,
  BellOff,
  CheckCheck,
  Search,
  Send,
  SlidersHorizontal,
  Trash2,
  Webhook,
} from "../icons";
import type { NotificationSource } from "../automation";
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
import { useUI } from "../ui-preferences";
import { useNotifications, useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { NotificationsPanel } from "../components/NotificationsPanel";
import { PriceAlertsManager } from "../components/PriceAlertsManager";
import { solscanTxUrl } from "../components/wallets/wallet-helpers";

export type NotificationsPageTab = "inbox" | "rules" | "telegram" | "webhooks";

const NOTIF_TABS: readonly {
  id: NotificationsPageTab;
  label: string;
  icon: typeof Bell;
}[] = [
  { id: "inbox", label: "Inbox", icon: Bell },
  { id: "rules", label: "Rules & Alerts", icon: SlidersHorizontal },
  { id: "telegram", label: "Telegram", icon: Send },
  { id: "webhooks", label: "Webhooks", icon: Webhook },
];

function resolveNotifTab(rawTab: string): NotificationsPageTab {
  switch (rawTab) {
    case "inbox":
    case "rules":
    case "telegram":
    case "webhooks":
      return rawTab;
    default:
      return "inbox";
  }
}

export function NotificationsWorkspace() {
  const { t } = useUI();
  const { core, tab, navigate, openSettingsModal } = useWorkspace();
  const {
    liveNotices,
    refreshLiveNotices,
    unread,
    markAllLiveNoticesRead,
    markLiveNoticeRead,
    markSourceLiveNoticesRead,
    clearLiveNotices,
    loadMoreLiveNotices,
    canLoadMoreNotices,
    notificationPrefs,
    updateNotificationPrefs,
  } = useNotifications();

  const activeTab = resolveNotifTab(tab);
  const [retryId, setRetryId] = useState("");
  const [deliveryNote, setDeliveryNote] = useState("");
  useEffect(() => {
    if (activeTab === "inbox") void refreshLiveNotices();
  }, [activeTab, refreshLiveNotices]);
  async function retryWebhook(id: string) {
    setRetryId(id);
    setDeliveryNote("");
    try {
      const r = await core.request<{ deliveryStatus: string }>(
        "automation/notifications/retry-webhook",
        "POST",
        { id },
      );
      setDeliveryNote(
        r.deliveryStatus.includes("webhook-delivered")
          ? t("Webhook delivered")
          : t("Delivery unconfirmed. Check notification history."),
      );
    } catch (err) {
      setDeliveryNote(
        err instanceof Error ? err.message : t("Webhook retry failed"),
      );
    } finally {
      await refreshLiveNotices();
      setRetryId("");
    }
  }
  const bodyRef = useRef<HTMLDivElement>(null);
  const [filter, setFilter] = useState<"all" | NotificationSource>("all");
  const [unreadOnly, setUnreadOnly] = useState(false);
  const [query, setQuery] = useState("");

  useEffect(() => {
    if (bodyRef.current) bodyRef.current.scrollTop = 0;
  }, [activeTab]);

  const unreadBySource = useMemo(() => {
    const counts: Record<string, number> = {};
    for (const n of liveNotices) {
      if (n.read) continue;
      const src = resolveNotificationSource(n.source, n.kind);
      counts[src] = (counts[src] ?? 0) + 1;
    }
    return counts;
  }, [liveNotices]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return liveNotices.filter((n) => {
      if (unreadOnly && n.read) return false;
      if (
        filter !== "all" &&
        resolveNotificationSource(n.source, n.kind) !== filter
      ) {
        return false;
      }
      if (!needle) return true;
      return `${n.title} ${n.body ?? ""} ${n.ticker ?? ""}`
        .toLowerCase()
        .includes(needle);
    });
  }, [liveNotices, filter, unreadOnly, query]);

  const activeScopeUnread =
    filter === "all" ? unread : (unreadBySource[filter] ?? 0);

  if (core.mode !== "ready") {
    return (
      <section
        className="wt-pane-shell hub-shell"
        aria-label={t("Notifications")}
      >
        <div className="hub-disconnected">
          <h1>{t("Notifications")}</h1>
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
      aria-label={t("Notifications")}
      data-testid="notifications-workspace"
    >
      <h1 className="sr-only">{t("Notifications")}</h1>

      <header className="wt-subbar">
        <div className="wt-subbar-left">
          <div
            className="hub-subbar-tabs"
            role="tablist"
            aria-label={t("Notifications")}
          >
            {NOTIF_TABS.map((item) => {
              const Icon = item.icon;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  data-testid={`notifications-tab-${item.id}`}
                  aria-selected={activeTab === item.id}
                  className={`hub-subbar-tab${activeTab === item.id ? " is-active" : ""}`}
                  onClick={() => navigate(`notifications/${item.id}`)}
                >
                  <Icon size={13} aria-hidden="true" />
                  <span>{t(item.label)}</span>
                  {item.id === "inbox" && unread > 0 && (
                    <span className="hub-tab-badge">
                      {unread > 99 ? "99+" : unread}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </div>
        <div className="wt-subbar-actions">
          <button
            type="button"
            className="wt-btn-soft"
            aria-pressed={notificationPrefs.dnd}
            onClick={() =>
              void updateNotificationPrefs({
                ...notificationPrefs,
                dnd: !notificationPrefs.dnd,
              })
            }
          >
            {notificationPrefs.dnd ? (
              <BellOff size={13} aria-hidden="true" />
            ) : (
              <Bell size={13} aria-hidden="true" />
            )}
            <span>
              {notificationPrefs.dnd
                ? t("Resume notifications")
                : t("Do not disturb")}
            </span>
          </button>
          {activeTab === "inbox" && (
            <>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={activeScopeUnread === 0}
                onClick={() => {
                  if (filter === "all") {
                    void markAllLiveNoticesRead();
                  } else {
                    void markSourceLiveNoticesRead(filter);
                  }
                }}
              >
                <CheckCheck size={13} aria-hidden="true" />
                <span>{t("Mark all read")}</span>
              </button>
              <button
                type="button"
                className="wt-icon-btn"
                aria-label={t("Clear")}
                title={t("Clear")}
                disabled={liveNotices.length === 0}
                onClick={() =>
                  void clearLiveNotices(filter === "all" ? undefined : filter)
                }
              >
                <Trash2 size={14} aria-hidden="true" />
              </button>
            </>
          )}
        </div>
      </header>

      <div ref={bodyRef} className="hub-body">
        <div className="hub-container">
          {activeTab === "inbox" ? (
            <>
              <div className="ntf-inbox-toolbar">
                <div
                  className="ntf-inbox-filters"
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
                  {NOTIFICATION_SOURCES.map((src) => {
                    const count = unreadBySource[src] ?? 0;
                    return (
                      <button
                        key={src}
                        type="button"
                        role="tab"
                        aria-selected={filter === src}
                        className={`f-inbox-tab${filter === src ? " is-active" : ""}`}
                        onClick={() => setFilter(src)}
                      >
                        <span>{t(notificationSourceLabel(src))}</span>
                        {count > 0 && (
                          <span className="f-inbox-tab-count">
                            {count > 99 ? "99+" : count}
                          </span>
                        )}
                      </button>
                    );
                  })}
                  <button
                    type="button"
                    aria-pressed={unreadOnly}
                    className={`f-inbox-unread-toggle${unreadOnly ? " is-active" : ""}`}
                    onClick={() => setUnreadOnly((v) => !v)}
                  >
                    {t("Unread")}
                  </button>
                </div>

                <label className="ntf-inbox-search">
                  <Search size={13} aria-hidden="true" />
                  <span className="sr-only">{t("Search notifications")}</span>
                  <input
                    type="search"
                    data-shortcut-search="1"
                    placeholder={t("Search notifications")}
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                  />
                </label>
              </div>

              {filtered.length === 0 ? (
                <p className="empty">
                  {t("No notifications in this category.")}
                </p>
              ) : (
                <div
                  className="ntf-inbox-list"
                  data-testid="notifications-inbox-list"
                >
                  {deliveryNote && <p role="status">{deliveryNote}</p>}
                  {filtered.map((n) => {
                    const src = resolveNotificationSource(n.source, n.kind);
                    const tone = resolveNotificationTone(n.tone, n.severity);
                    const visual = resolveAlertVisualMeta({
                      title: n.title,
                      category: n.category,
                      source: src,
                      tone,
                    });
                    const txHref = n.txSignature
                      ? solscanTxUrl(n.txSignature)
                      : "";
                    const atMs =
                      n.createdAt > 1e12 ? n.createdAt : n.createdAt * 1000;
                    return (
                      <Fragment key={n.id}>
                        <button
                          type="button"
                          className={`ntf-inbox-row${n.read ? "" : " is-unread"}`}
                          onClick={() => {
                            if (!n.read) void markLiveNoticeRead(n.id);
                            if (n.actionRoute) {
                              navigate(n.actionRoute);
                            }
                          }}
                        >
                          <span
                            className={`f-inbox-item-icon is-${tone}`}
                            aria-hidden="true"
                          >
                            <ActionGlyph kind={visual.icon} size={13} />
                          </span>
                          <span className="ntf-inbox-row-main">
                            <span className="ntf-inbox-row-head">
                              <span className="ntf-inbox-row-title">
                                {n.title}
                              </span>
                              <span className="f-inbox-src-tag">
                                {t(notificationSourceLabel(src))}
                              </span>
                              {n.ticker && (
                                <span className="pill mono">{n.ticker}</span>
                              )}
                            </span>
                            {n.body && (
                              <span className="ntf-inbox-row-body">
                                {n.body}
                              </span>
                            )}
                          </span>
                          <span className="ntf-inbox-row-meta mono">
                            {txHref && (
                              <a
                                href={txHref}
                                target="_blank"
                                rel="noreferrer"
                                className="f-inbox-tx-link"
                                onClick={(e) => e.stopPropagation()}
                              >
                                {`${n.txSignature!.slice(0, 6)}…${n.txSignature!.slice(-4)}`}
                              </a>
                            )}
                            {n.deliveryStatus && (
                              <span>
                                {n.deliveryStatus.replace(
                                  /webhook-rate-limited:[^,]+/g,
                                  t("Webhook rate limited"),
                                )}
                              </span>
                            )}
                            <span>{atMs > 0 ? formatAlertAge(atMs) : ""}</span>
                          </span>
                        </button>
                        {n.deliveryStatus?.includes(
                          "webhook-rate-limited:",
                        ) && (
                          <button
                            type="button"
                            className="wt-btn-soft"
                            disabled={!!retryId}
                            onClick={() => void retryWebhook(n.id)}
                          >
                            {t("Retry webhook")} · {n.title}
                          </button>
                        )}
                      </Fragment>
                    );
                  })}
                </div>
              )}

              {canLoadMoreNotices && (
                <div>
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => void loadMoreLiveNotices()}
                  >
                    {t("Load more")}
                  </button>
                </div>
              )}
            </>
          ) : (
            <>
              {activeTab === "rules" && <PriceAlertsManager />}
              <NotificationsPanel section={activeTab} />
            </>
          )}
        </div>
      </div>

      <WorkspaceTelemetry
        left={
          <>
            <span className="wt-tbar-item f-mono">
              {t("Unread")} <b>{unread}</b>
            </span>
            {notificationPrefs.dnd && (
              <span className="wt-tbar-item">{t("Do not disturb")}</span>
            )}
          </>
        }
        right={
          <button
            type="button"
            className="wt-tbar-btn"
            onClick={() => navigate("tasks")}
          >
            {t("Tasks")}
          </button>
        }
      />
    </section>
  );
}
