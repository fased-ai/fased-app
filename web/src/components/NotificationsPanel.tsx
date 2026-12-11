import { useEffect, useState } from "react";
import {
  formatChatIdsInput,
  getInboundWebhookConfig,
  getTelegramConfig,
  getWebhookConfig,
  parseChatIdsInput,
  rotateInboundWebhookSecret,
  saveInboundWebhookConfig,
  saveTelegramConfig,
  saveWebhookConfig,
  sendTelegramTest,
  sendTestNotification,
  sendWebhookTest,
  simulateTelegramCommand,
  type InboundWebhookConfig,
  type TelegramCommandReply,
  type TelegramConfigView,
  type WebhookConfigView,
} from "../automation";
import {
  dispatchOSNotification,
  getOSNotificationPermission,
  getOSNotificationsEnabled,
  isOSNotificationSupported,
  requestOSNotificationPermission,
  setOSNotificationsEnabled,
  type OSNotificationPermission,
} from "../os-notifications";
import { ENGINE_NOTIFICATION_CATALOG } from "../notifications";
import type { NotificationSource, NotificationStyle } from "../automation";
import { playTradingSound } from "../notifications-audio";
import {
  Bell,
  ChevronDown,
  ChevronRight,
  Monitor,
  Send,
  Volume2,
  Webhook,
} from "../icons";
import { useUI } from "../ui-preferences";
import { useNotifications, useWorkspace } from "../workspace";

export type NotificationsPanelSection =
  "all" | "rules" | "telegram" | "webhooks";

export function NotificationsPanel({
  section = "all",
}: {
  section?: NotificationsPanelSection;
} = {}) {
  const { t } = useUI();
  const { core } = useWorkspace();
  const { notificationPrefs, updateNotificationPrefs, pushNotification } =
    useNotifications();

  const [expandedEngine, setExpandedEngine] =
    useState<NotificationSource | null>(null);

  const [tg, setTg] = useState<TelegramConfigView | null>(null);
  const [tgEnabled, setTgEnabled] = useState(false);
  const [tgToken, setTgToken] = useState("");
  const [chatIdsText, setChatIdsText] = useState("");
  const [minUrgencyPct, setMinUrgencyPct] = useState("70");
  const [notifyApproval, setNotifyApproval] = useState(true);
  const [notifyKill, setNotifyKill] = useState(true);
  const [tgBusy, setTgBusy] = useState(false);
  const [tgError, setTgError] = useState("");

  const [simChatId, setSimChatId] = useState("");
  const [simCmd, setSimCmd] = useState("/status");
  const [simReply, setSimReply] = useState<TelegramCommandReply | null>(null);

  const [wh, setWh] = useState<WebhookConfigView | null>(null);
  const [whEnabled, setWhEnabled] = useState(false);
  const [whEndpoint, setWhEndpoint] = useState("");
  const [whSecret, setWhSecret] = useState("");
  const [whBusy, setWhBusy] = useState(false);
  const [whError, setWhError] = useState("");
  const [inWh, setInWh] = useState<InboundWebhookConfig | null>(null);
  const [inWhEnabled, setInWhEnabled] = useState(false);
  const [inWhVenue, setInWhVenue] = useState("hyperliquid");
  const [inWhSymbols, setInWhSymbols] = useState("");
  const [inWhSecretOnce, setInWhSecretOnce] = useState("");
  const [inWhBusy, setInWhBusy] = useState(false);
  const [inWhError, setInWhError] = useState("");
  const [inWhCopied, setInWhCopied] = useState("");
  const [osNotifyEnabled, setOsNotifyEnabled] = useState<boolean>(() =>
    getOSNotificationsEnabled(),
  );
  const [osPerm, setOsPerm] = useState<OSNotificationPermission>(() =>
    getOSNotificationPermission(),
  );
  const [osNote, setOsNote] = useState("");
  const [engineTestNote, setEngineTestNote] = useState("");

  useEffect(() => {
    const syncPerm = () => setOsPerm(getOSNotificationPermission());
    window.addEventListener("focus", syncPerm);
    document.addEventListener("visibilitychange", syncPerm);
    return () => {
      window.removeEventListener("focus", syncPerm);
      document.removeEventListener("visibilitychange", syncPerm);
    };
  }, []);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let cancelled = false;
    void Promise.all([
      getTelegramConfig(core),
      getWebhookConfig(core),
      getInboundWebhookConfig(core),
    ]).then(
      ([tgRes, whRes, inWhRes]) => {
        if (cancelled) return;
        setTg(tgRes);
        setTgEnabled(tgRes.enabled);
        setChatIdsText(formatChatIdsInput(tgRes.allowedChatIds));
        setMinUrgencyPct(String(Math.round((tgRes.minUrgency ?? 0.7) * 100)));
        setNotifyApproval(tgRes.notifyOnApproval);
        setNotifyKill(tgRes.notifyOnKillSwitch);
        if (tgRes.allowedChatIds?.[0]) {
          setSimChatId(String(tgRes.allowedChatIds[0]));
        }
        setWh(whRes);
        setWhEnabled(whRes.enabled);
        setWhEndpoint(whRes.endpoint ?? "");
        setInWh(inWhRes);
        setInWhEnabled(inWhRes.enabled);
        setInWhVenue(inWhRes.defaultVenue || "hyperliquid");
        setInWhSymbols((inWhRes.allowedSymbols ?? []).join(", "));
      },
      (err) => {
        if (cancelled) return;
        setTgError(err instanceof Error ? err.message : t("Status unknown"));
      },
    );
    return () => {
      cancelled = true;
    };
  }, [core, t]);

  if (core.mode !== "ready") return null;

  async function submitTelegram(clearToken = false) {
    if (tgBusy) return;
    setTgBusy(true);
    setTgError("");
    try {
      const chatIds = parseChatIdsInput(chatIdsText);
      const updated = await saveTelegramConfig(core, {
        enabled: tgEnabled,
        botToken: clearToken ? undefined : tgToken.trim() || undefined,
        clearToken,
        allowedChatIds: chatIds,
        minUrgency:
          Math.max(0, Math.min(100, Number(minUrgencyPct) || 0)) / 100,
        notifyOnApproval: notifyApproval,
        notifyOnKillSwitch: notifyKill,
      });
      setTg(updated);
      setTgToken("");
      if (!simChatId && updated.allowedChatIds?.[0]) {
        setSimChatId(String(updated.allowedChatIds[0]));
      }
    } catch (err) {
      setTgError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setTgBusy(false);
    }
  }

  async function handleSendTest() {
    if (tgBusy) return;
    setTgBusy(true);
    setTgError("");
    try {
      const updated = await sendTelegramTest(core);
      setTg(updated);
    } catch (err) {
      setTgError(err instanceof Error ? err.message : t("Test failed"));
    } finally {
      setTgBusy(false);
    }
  }

  async function handleSimulateCommand() {
    if (tgBusy) return;
    const chatID = Number(simChatId.trim());
    if (!Number.isSafeInteger(chatID) || chatID === 0) {
      setTgError(t("Enter a valid numeric chat ID"));
      return;
    }
    setTgBusy(true);
    setTgError("");
    try {
      const res = await simulateTelegramCommand(core, chatID, simCmd);
      setSimReply(res);
      const refreshed = await getTelegramConfig(core);
      setTg(refreshed);
    } catch (err) {
      setTgError(err instanceof Error ? err.message : t("Command failed"));
    } finally {
      setTgBusy(false);
    }
  }

  async function submitWebhook(clearSecret = false) {
    if (whBusy) return;
    setWhBusy(true);
    setWhError("");
    try {
      const updated = await saveWebhookConfig(core, {
        enabled: whEnabled,
        endpoint: whEndpoint.trim(),
        secret: clearSecret ? undefined : whSecret.trim() || undefined,
        clearSecret,
      });
      setWh(updated);
      setWhSecret("");
    } catch (err) {
      setWhError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setWhBusy(false);
    }
  }

  async function handleWebhookTest() {
    if (whBusy) return;
    setWhBusy(true);
    setWhError("");
    try {
      const updated = await sendWebhookTest(core);
      setWh(updated);
    } catch (err) {
      setWhError(err instanceof Error ? err.message : t("Test failed"));
    } finally {
      setWhBusy(false);
    }
  }

  async function submitInboundWebhook() {
    if (inWhBusy) return;
    setInWhBusy(true);
    setInWhError("");
    try {
      const syms = inWhSymbols
        .split(/[\s,]+/)
        .map((s) => s.trim().toUpperCase())
        .filter(Boolean);
      const updated = await saveInboundWebhookConfig(core, {
        enabled: inWhEnabled,
        defaultVenue: inWhVenue,
        allowedSymbols: syms,
      });
      setInWh(updated);
    } catch (err) {
      setInWhError(err instanceof Error ? err.message : t("Save failed"));
    } finally {
      setInWhBusy(false);
    }
  }

  async function handleRotateInboundSecret() {
    if (inWhBusy) return;
    setInWhBusy(true);
    setInWhError("");
    try {
      const res = await rotateInboundWebhookSecret(core);
      setInWh(res.config);
      setInWhSecretOnce(res.secret);
    } catch (err) {
      setInWhError(err instanceof Error ? err.message : t("Rotate failed"));
    } finally {
      setInWhBusy(false);
    }
  }

  function copyInboundText(kind: string, val: string) {
    if (!val || typeof navigator === "undefined" || !navigator.clipboard)
      return;
    void navigator.clipboard.writeText(val).then(() => {
      setInWhCopied(kind);
      window.setTimeout(() => setInWhCopied(""), 1800);
    });
  }

  async function handleToggleOSNotifications(checked: boolean) {
    setOsNote("");
    if (!isOSNotificationSupported()) {
      setOsPerm("unsupported");
      setOsNotifyEnabled(false);
      setOSNotificationsEnabled(false);
      return;
    }
    if (!checked) {
      setOsNotifyEnabled(false);
      setOSNotificationsEnabled(false);
      return;
    }
    const perm =
      osPerm === "granted"
        ? "granted"
        : await requestOSNotificationPermission();
    setOsPerm(perm);
    const enabled = perm === "granted";
    setOsNotifyEnabled(enabled);
    setOSNotificationsEnabled(enabled);
    if (!enabled) {
      setOsNote(t("Denied"));
    }
  }

  function handleTestOSNotification() {
    setOsNote("");
    if (osPerm !== "granted") {
      setOsNote(t("Denied"));
      return;
    }
    dispatchOSNotification(
      `test-${Date.now()}`,
      "Fased",
      t("Browser notifications"),
      true,
    );
  }

  async function handleTestEngine(src: NotificationSource) {
    const label =
      ENGINE_NOTIFICATION_CATALOG.find((e) => e.id === src)?.label ?? src;
    const actionRoute =
      src === "wallets"
        ? "wallets/overview"
        : src === "system"
          ? "notifications/inbox"
          : src;
    const soundKind =
      src === "trade"
        ? "reveal"
        : src === "mine"
          ? "win"
          : src === "wallets"
            ? "closing"
            : "fill";
    if (notificationPrefs.engines[src]?.channels.sound) {
      playTradingSound(soundKind, "all", { force: true });
    }
    setEngineTestNote("");
    if (core.mode === "ready") {
      try {
        await sendTestNotification(core, {
          source: src,
          severity: src === "news" || src === "wallets" ? "warn" : "info",
          tone: src === "news" || src === "wallets" ? "warn" : "info",
          sound: soundKind,
          title: `${t(label)} · ${t("Test notification")}`,
          body: `${t("Style")}: ${notificationPrefs.engines[src].style}`,
          actionRoute,
          actionLabel: t("Open"),
        });
        setEngineTestNote(`${t(label)}: ${t("Test notification")}`);
        return;
      } catch {
        // Fall through to local preview toast if offline/fixture.
      }
    }
    pushNotification({
      source: src,
      tone: src === "news" || src === "wallets" ? "warn" : "info",
      title: `${t(label)} · ${t("Test notification")}`,
      detail: `${t("Style")}: ${notificationPrefs.engines[src].style}`,
      actionRoute,
      actionLabel: t("Open"),
      sound: notificationPrefs.engines[src].channels.sound
        ? soundKind
        : undefined,
      record: false,
    });
    setEngineTestNote(`${t(label)}: ${t("Test notification")}`);
  }

  const showRules = section === "all" || section === "rules";
  const showTelegram = section === "all" || section === "telegram";
  const showWebhooks = section === "all" || section === "webhooks";

  return (
    <>
      {showRules && (
        <div
          className="settings-modal-card"
          data-testid="notifications-global-card"
        >
          <div className="settings-modal-row">
            <strong>{t("Global alert controls")}</strong>
            <label className="settings-checkbox-label">
              <input
                type="checkbox"
                checked={notificationPrefs.dnd}
                onChange={(e) =>
                  void updateNotificationPrefs({
                    ...notificationPrefs,
                    dnd: e.target.checked,
                  })
                }
              />
              {t("Do not disturb")}
            </label>
          </div>

          <div className="f-ntf-global-grid">
            <div className="settings-field">
              <span>{t("Sound mode")}</span>
              <div className="settings-mcp-form-actions">
                {(
                  [
                    ["all", "All cues"],
                    ["important", "Key alerts"],
                    ["muted", "Muted"],
                  ] as const
                ).map(([mode, label]) => (
                  <button
                    key={mode}
                    type="button"
                    className={
                      notificationPrefs.soundMode === mode
                        ? "primary"
                        : "secondary"
                    }
                    onClick={() => {
                      void updateNotificationPrefs({
                        ...notificationPrefs,
                        soundMode: mode,
                      });
                      if (mode !== "muted") {
                        playTradingSound("fill", mode, { force: true });
                      }
                    }}
                  >
                    {t(label)}
                  </button>
                ))}
                <button
                  type="button"
                  className="secondary"
                  onClick={() =>
                    playTradingSound(
                      "win",
                      notificationPrefs.soundMode === "muted"
                        ? "all"
                        : notificationPrefs.soundMode,
                      { force: true },
                    )
                  }
                >
                  {t("Test chime")}
                </button>
              </div>
            </div>

            <label className="settings-field">
              <span>{t("Max simultaneous toasts")}</span>
              <select
                aria-label={t("Max simultaneous toasts")}
                value={String(notificationPrefs.maxVisibleToasts)}
                onChange={(e) =>
                  void updateNotificationPrefs({
                    ...notificationPrefs,
                    maxVisibleToasts: Number(e.target.value) || 4,
                  })
                }
              >
                <option value="2">2</option>
                <option value="3">3</option>
                <option value="4">4</option>
              </select>
            </label>

            <label className="settings-field">
              <span>{t("Auto-dismiss")}</span>
              <select
                aria-label={t("Auto-dismiss")}
                value={notificationPrefs.dismissPreset}
                onChange={(e) =>
                  void updateNotificationPrefs({
                    ...notificationPrefs,
                    dismissPreset: e.target
                      .value as typeof notificationPrefs.dismissPreset,
                  })
                }
              >
                <option value="short">{t("Short")}</option>
                <option value="normal">{t("Normal")}</option>
                <option value="long">{t("Long")}</option>
              </select>
            </label>
          </div>
        </div>
      )}

      {showRules && (
        <div
          className="settings-modal-card"
          data-testid="notifications-engines-card"
        >
          <div className="settings-modal-row">
            <strong>{t("Engines & services")}</strong>
            <span className="pill">
              {`${Object.values(notificationPrefs.engines).filter((e) => e.enabled).length} / ${ENGINE_NOTIFICATION_CATALOG.length}`}
            </span>
          </div>
          {engineTestNote && (
            <p className="subtle f-mono ntf-alerts-feedback" role="status">
              {engineTestNote}
            </p>
          )}

          <div className="f-ntf-engine-list">
            {ENGINE_NOTIFICATION_CATALOG.map((meta) => {
              const pref = notificationPrefs.engines[meta.id];
              const isExpanded = expandedEngine === meta.id;
              const channelDefs = [
                {
                  key: "inApp" as const,
                  label: t("In-app overlay"),
                  icon: Bell,
                },
                {
                  key: "sound" as const,
                  label: t("Sound"),
                  icon: Volume2,
                },
                {
                  key: "osPush" as const,
                  label: t("Browser notifications"),
                  icon: Monitor,
                },
                {
                  key: "telegram" as const,
                  label: t("Telegram"),
                  icon: Send,
                },
                {
                  key: "webhook" as const,
                  label: t("Webhook"),
                  icon: Webhook,
                },
              ];
              return (
                <div
                  key={meta.id}
                  className="f-ntf-engine-item"
                  data-testid={`engine-notify-${meta.id}`}
                >
                  <div className="f-ntf-engine-row">
                    <div className="f-ntf-engine-lead">
                      <label className="settings-checkbox-label">
                        <input
                          type="checkbox"
                          checked={pref.enabled}
                          onChange={(e) =>
                            void updateNotificationPrefs({
                              ...notificationPrefs,
                              engines: {
                                ...notificationPrefs.engines,
                                [meta.id]: {
                                  ...pref,
                                  enabled: e.target.checked,
                                },
                              },
                            })
                          }
                        />
                        <strong>{t(meta.label)}</strong>
                      </label>
                    </div>

                    <div className="f-ntf-engine-controls">
                      <select
                        className="f-ntf-style-select"
                        aria-label={`${t(meta.label)} ${t("Alert style")}`}
                        value={pref.style}
                        disabled={!pref.enabled}
                        onChange={(e) =>
                          void updateNotificationPrefs({
                            ...notificationPrefs,
                            engines: {
                              ...notificationPrefs.engines,
                              [meta.id]: {
                                ...pref,
                                style: e.target.value as NotificationStyle,
                              },
                            },
                          })
                        }
                      >
                        <option value="toast">{t("Toast")}</option>
                        <option value="ticker">{t("Top ticker")}</option>
                        <option value="pill">{t("Compact pill")}</option>
                        <option value="action_card">{t("Action card")}</option>
                        <option value="banner">{t("Banner")}</option>
                        <option value="inbox">{t("Inbox only")}</option>
                        <option value="off">{t("Off")}</option>
                      </select>

                      <div className="f-ntf-ch-group" role="group">
                        {channelDefs.map((ch) => {
                          const Icon = ch.icon;
                          const active = pref.channels[ch.key];
                          return (
                            <button
                              key={ch.key}
                              type="button"
                              className="f-ntf-ch-btn"
                              disabled={!pref.enabled}
                              aria-pressed={active}
                              aria-label={`${t(meta.label)} · ${ch.label}`}
                              title={ch.label}
                              onClick={() =>
                                void updateNotificationPrefs({
                                  ...notificationPrefs,
                                  engines: {
                                    ...notificationPrefs.engines,
                                    [meta.id]: {
                                      ...pref,
                                      channels: {
                                        ...pref.channels,
                                        [ch.key]: !active,
                                      },
                                    },
                                  },
                                })
                              }
                            >
                              <Icon size={13} aria-hidden="true" />
                            </button>
                          );
                        })}
                      </div>

                      <button
                        type="button"
                        className="secondary"
                        disabled={!pref.enabled}
                        onClick={() => handleTestEngine(meta.id)}
                      >
                        {t("Test")}
                      </button>

                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-expanded={isExpanded}
                        aria-label={`${t(meta.label)} ${t("Event filters")}`}
                        onClick={() =>
                          setExpandedEngine(isExpanded ? null : meta.id)
                        }
                      >
                        {isExpanded ? (
                          <ChevronDown size={14} aria-hidden="true" />
                        ) : (
                          <ChevronRight size={14} aria-hidden="true" />
                        )}
                      </button>
                    </div>
                  </div>

                  {isExpanded && (
                    <div className="f-ntf-events-grid">
                      {meta.events.map((ev) => (
                        <label key={ev.key} className="settings-checkbox-label">
                          <input
                            type="checkbox"
                            checked={pref.events[ev.key] !== false}
                            disabled={!pref.enabled}
                            onChange={(e) =>
                              void updateNotificationPrefs({
                                ...notificationPrefs,
                                engines: {
                                  ...notificationPrefs.engines,
                                  [meta.id]: {
                                    ...pref,
                                    events: {
                                      ...pref.events,
                                      [ev.key]: e.target.checked,
                                    },
                                  },
                                },
                              })
                            }
                          />
                          {t(ev.label)}
                        </label>
                      ))}
                      {meta.id === "news" && (
                        <label className="settings-checkbox-label">
                          <span>{t("Min urgency (%)")}</span>
                          <input
                            type="number"
                            step="5"
                            min="0"
                            max="100"
                            style={{ width: 68 }}
                            value={String(
                              Math.round((pref.minUrgency ?? 0.75) * 100),
                            )}
                            onChange={(e) => {
                              const pct = Math.max(
                                0,
                                Math.min(100, Number(e.target.value) || 0),
                              );
                              void updateNotificationPrefs({
                                ...notificationPrefs,
                                engines: {
                                  ...notificationPrefs.engines,
                                  news: {
                                    ...pref,
                                    minUrgency: pct / 100,
                                  },
                                },
                              });
                            }}
                          />
                        </label>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      {showTelegram && (
        <div className="settings-modal-card" data-testid="telegram-card">
          <div className="settings-modal-row">
            <strong>{t("Telegram bot")}</strong>
            <span className="pill">
              {tg?.enabled ? t("Enabled") : t("Disabled")}
            </span>
          </div>

          <dl className="settings-detail-kv">
            <div>
              <dt>{t("Bot token")}</dt>
              <dd>{tg?.hasBotToken ? t("Saved") : t("Not set")}</dd>
            </div>
            <div>
              <dt>{t("Allowed chat IDs")}</dt>
              <dd className="mono">
                {tg?.allowedChatIds?.length
                  ? formatChatIdsInput(tg.allowedChatIds)
                  : t("None")}
              </dd>
            </div>
            <div>
              <dt>{t("Min urgency")}</dt>
              <dd className="mono">
                {`${Math.round((tg?.minUrgency ?? 0.7) * 100)}%`}
              </dd>
            </div>
          </dl>

          <form
            className="settings-mcp-form"
            aria-label={t("Telegram bot")}
            onSubmit={(e) => {
              e.preventDefault();
              void submitTelegram(false);
            }}
          >
            <label className="settings-checkbox-label">
              <input
                type="checkbox"
                checked={tgEnabled}
                disabled={tgBusy}
                onChange={(e) => setTgEnabled(e.target.checked)}
              />
              {t("Enable Telegram bot")}
            </label>
            <div className="settings-inline-form">
              <input
                type="password"
                autoComplete="off"
                aria-label={t("Bot token")}
                placeholder={t("Bot token")}
                value={tgToken}
                disabled={tgBusy}
                onChange={(e) => setTgToken(e.target.value)}
              />
              <input
                type="text"
                aria-label={t("Allowed chat IDs")}
                placeholder="777001"
                value={chatIdsText}
                disabled={tgBusy}
                onChange={(e) => setChatIdsText(e.target.value)}
              />
              <input
                type="number"
                step="5"
                min="0"
                max="100"
                aria-label={t("Min urgency (%)")}
                value={minUrgencyPct}
                disabled={tgBusy}
                onChange={(e) => setMinUrgencyPct(e.target.value)}
              />
            </div>
            <div className="settings-mcp-form-actions">
              <label className="settings-checkbox-label">
                <input
                  type="checkbox"
                  checked={notifyApproval}
                  disabled={tgBusy}
                  onChange={(e) => setNotifyApproval(e.target.checked)}
                />
                {t("Approval alerts")}
              </label>
              <label className="settings-checkbox-label">
                <input
                  type="checkbox"
                  checked={notifyKill}
                  disabled={tgBusy}
                  onChange={(e) => setNotifyKill(e.target.checked)}
                />
                {t("Kill switch alerts")}
              </label>
              <button type="submit" className="primary" disabled={tgBusy}>
                {t("Save")}
              </button>
              {tg?.hasBotToken && (
                <button
                  type="button"
                  className="secondary"
                  disabled={tgBusy}
                  onClick={() => void submitTelegram(true)}
                >
                  {t("Clear token")}
                </button>
              )}
              <button
                type="button"
                className="secondary"
                disabled={tgBusy}
                onClick={() => void handleSendTest()}
              >
                {t("Send test")}
              </button>
            </div>
          </form>

          <form
            className="settings-inline-form"
            aria-label={t("Command simulator")}
            onSubmit={(e) => {
              e.preventDefault();
              void handleSimulateCommand();
            }}
          >
            <input
              type="text"
              aria-label={t("Simulator chat ID")}
              placeholder="777001"
              value={simChatId}
              disabled={tgBusy}
              onChange={(e) => setSimChatId(e.target.value)}
            />
            <input
              type="text"
              aria-label={t("Telegram command")}
              placeholder="/status"
              value={simCmd}
              disabled={tgBusy}
              onChange={(e) => setSimCmd(e.target.value)}
            />
            <button type="submit" className="secondary" disabled={tgBusy}>
              {t("Run command")}
            </button>
          </form>

          {simReply && (
            <div
              className="settings-mcp-server-row"
              data-testid="telegram-sim-result"
            >
              <div className="settings-mcp-server-badges">
                <span className="pill">
                  {simReply.authorized ? t("Authorized") : t("Rejected")}
                </span>
                {simReply.command && (
                  <code className="mono">{`/${simReply.command}`}</code>
                )}
              </div>
              <div className="settings-mcp-tools">{simReply.text}</div>
            </div>
          )}

          {tg?.recentDeliveries?.length ? (
            <div
              className="settings-mcp-server-list"
              data-testid="telegram-deliveries"
            >
              {tg.recentDeliveries.slice(0, 4).map((d) => (
                <div key={d.id} className="settings-mcp-server-row">
                  <div className="settings-mcp-server-meta">
                    <strong>{d.title}</strong>
                    <code className="mono">{String(d.chatId)}</code>
                    <span className="pill">{d.status}</span>
                  </div>
                </div>
              ))}
            </div>
          ) : null}

          {tgError && <p role="alert">{tgError}</p>}
        </div>
      )}

      {showWebhooks && (
        <div className={section === "webhooks" ? "hub-two-col" : undefined}>
          <div className="settings-modal-card" data-testid="webhook-card">
            <div className="settings-modal-row">
              <strong>{t("Webhook delivery")}</strong>
              <span className="pill">
                {wh?.enabled ? t("Enabled") : t("Disabled")}
              </span>
            </div>

            <form
              className="settings-mcp-form"
              aria-label={t("Webhook delivery")}
              onSubmit={(e) => {
                e.preventDefault();
                void submitWebhook(false);
              }}
            >
              <label className="settings-checkbox-label">
                <input
                  type="checkbox"
                  checked={whEnabled}
                  disabled={whBusy}
                  onChange={(e) => setWhEnabled(e.target.checked)}
                />
                {t("Enable webhook")}
              </label>
              <div className="settings-inline-form">
                <input
                  type="url"
                  aria-label={t("Webhook URL")}
                  placeholder="https://hooks.example.com/fased"
                  value={whEndpoint}
                  disabled={whBusy}
                  onChange={(e) => setWhEndpoint(e.target.value)}
                />
                <input
                  type="password"
                  autoComplete="off"
                  aria-label={t("Signing secret")}
                  placeholder={t("Signing secret")}
                  value={whSecret}
                  disabled={whBusy}
                  onChange={(e) => setWhSecret(e.target.value)}
                />
              </div>
              <div className="settings-mcp-form-actions">
                <button type="submit" className="primary" disabled={whBusy}>
                  {t("Save")}
                </button>
                <button
                  type="button"
                  className="secondary"
                  disabled={whBusy || !wh?.endpoint}
                  onClick={() => void handleWebhookTest()}
                >
                  {t("Test webhook")}
                </button>
                {wh?.hasSecret && (
                  <button
                    type="button"
                    className="secondary"
                    disabled={whBusy}
                    onClick={() => void submitWebhook(true)}
                  >
                    {t("Clear secret")}
                  </button>
                )}
                {wh?.lastStatus && (
                  <span className="pill mono">{wh.lastStatus}</span>
                )}
              </div>
            </form>

            {whError && <p role="alert">{whError}</p>}
          </div>

          <div
            className="settings-modal-card"
            data-testid="inbound-webhook-card"
          >
            <div className="settings-modal-row">
              <strong>{t("Inbound Webhook (TradingView)")}</strong>
              <span className="pill">
                {inWh?.enabled ? t("Enabled") : t("Disabled")}
              </span>
            </div>

            <form
              className="settings-mcp-form"
              aria-label={t("Inbound Webhook (TradingView)")}
              onSubmit={(e) => {
                e.preventDefault();
                void submitInboundWebhook();
              }}
            >
              <label className="settings-checkbox-label">
                <input
                  type="checkbox"
                  data-testid="inbound-webhook-enable-toggle"
                  checked={inWhEnabled}
                  disabled={inWhBusy}
                  onChange={(e) => setInWhEnabled(e.target.checked)}
                />
                {t("Enable inbound webhook")}
              </label>
              <div className="settings-inline-form">
                <select
                  aria-label={t("Default venue")}
                  value={inWhVenue}
                  disabled={inWhBusy}
                  onChange={(e) => setInWhVenue(e.target.value)}
                >
                  <option value="hyperliquid">Hyperliquid</option>
                  <option value="solana">Solana</option>
                  <option value="binance">Binance</option>
                  <option value="bybit">Bybit</option>
                </select>
                <input
                  type="text"
                  aria-label={t("Allowed symbols")}
                  placeholder="BTC, ETH, SOL"
                  value={inWhSymbols}
                  disabled={inWhBusy}
                  onChange={(e) => setInWhSymbols(e.target.value)}
                />
              </div>
              <div className="settings-mcp-form-actions">
                <button
                  type="submit"
                  className="primary"
                  data-testid="inbound-webhook-save-btn"
                  disabled={inWhBusy}
                >
                  {t("Save")}
                </button>
                <button
                  type="button"
                  className="secondary"
                  data-testid="inbound-webhook-rotate-btn"
                  disabled={inWhBusy}
                  onClick={() => void handleRotateInboundSecret()}
                >
                  {t("Rotate secret")}
                </button>
                {inWh?.secretMasked && (
                  <span className="pill mono">{inWh.secretMasked}</span>
                )}
                {inWh && inWh.receivedCount > 0 && (
                  <span className="pill mono">{`${inWh.receivedCount} ${t("Received")}`}</span>
                )}
              </div>
            </form>

            <div className="settings-mcp-tools">
              <div className="settings-modal-row">
                <code className="mono">{`${typeof window !== "undefined" ? window.location.origin : ""}/api/v1/webhooks/tradingview`}</code>
                <button
                  type="button"
                  className="secondary"
                  onClick={() =>
                    copyInboundText(
                      "url",
                      `${typeof window !== "undefined" ? window.location.origin : ""}/api/v1/webhooks/tradingview`,
                    )
                  }
                >
                  {inWhCopied === "url" ? t("Copied") : t("Copy")}
                </button>
              </div>
              {inWhSecretOnce && (
                <div
                  className="settings-modal-row"
                  data-testid="inbound-webhook-secret-once"
                >
                  <code className="mono">{inWhSecretOnce}</code>
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => copyInboundText("secret", inWhSecretOnce)}
                  >
                    {inWhCopied === "secret" ? t("Copied") : t("Copy")}
                  </button>
                </div>
              )}
              <code className="mono">
                {`{"ticker":"{{ticker}}","action":"{{strategy.order.action}}","price":{{close}},"notionalUsd":250,"alertId":"{{timenow}}","secret":"<token>"}`}
              </code>
            </div>

            {inWhError && <p role="alert">{inWhError}</p>}
          </div>
        </div>
      )}

      {showRules && (
        <div className="settings-modal-card" data-testid="browser-push-card">
          <div className="settings-modal-row">
            <strong>{t("Browser notifications")}</strong>
            <span className="pill">
              {osPerm === "granted"
                ? t("Granted")
                : osPerm === "denied"
                  ? t("Denied")
                  : osPerm === "unsupported"
                    ? t("Unsupported")
                    : t("Disabled")}
            </span>
          </div>
          <div className="settings-mcp-form-actions">
            <label className="settings-checkbox-label">
              <input
                type="checkbox"
                checked={osNotifyEnabled}
                disabled={!isOSNotificationSupported()}
                onChange={(e) =>
                  void handleToggleOSNotifications(e.target.checked)
                }
              />
              {t("Browser notifications")}
            </label>
            <label className="settings-checkbox-label">
              <input
                type="checkbox"
                checked={notificationPrefs.osPushOnlyWhenHidden}
                onChange={(e) =>
                  void updateNotificationPrefs({
                    ...notificationPrefs,
                    osPushOnlyWhenHidden: e.target.checked,
                  })
                }
              />
              {t("Only when unfocused")}
            </label>
            <button
              type="button"
              className="secondary"
              disabled={!isOSNotificationSupported() || osPerm !== "granted"}
              onClick={handleTestOSNotification}
            >
              {t("Test notification")}
            </button>
            {osNote && <span className="pill">{osNote}</span>}
          </div>
        </div>
      )}
    </>
  );
}
