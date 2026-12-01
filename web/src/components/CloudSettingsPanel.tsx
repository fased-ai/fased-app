import { useCallback, useEffect, useState, type FormEvent } from "react";
import type { AgentV2CoreClient } from "../agents-v2";
import {
  activateCloudEntitlement,
  clearCloudEntitlement,
  cloudTierLabel,
  createCloudApiKey,
  formatFeeRateBps,
  formatHyperliquidTenthsBps,
  getCloudStatus,
  getRunnerAlerts,
  getRunnerStatus,
  revokeCloudApiKey,
  saveRunnerAlert,
  syncCloudRunner,
  testRunnerAlert,
  updateCloudConfig,
  type CloudServiceConfig,
  type CloudStatusView,
  type RunnerAlertsView,
  type RunnerRemoteStatus,
} from "../cloud";
import {
  ArrowUpRight,
  Bell,
  Check,
  Copy,
  KeyRound,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from "../icons";
import { useUI } from "../ui-preferences";

export function CloudSettingsPanel({ core }: { core: AgentV2CoreClient }) {
  const { t } = useUI();
  const [status, setStatus] = useState<CloudStatusView | null>(null);
  const [cfg, setCfg] = useState<CloudServiceConfig | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const [entJson, setEntJson] = useState("");
  const [entOpen, setEntOpen] = useState(false);

  const [keyLabel, setKeyLabel] = useState("");
  const [keyScope, setKeyScope] = useState<"read" | "read_draft">("read");
  const [keyLimit, setKeyLimit] = useState("5000");
  const [mintedToken, setMintedToken] = useState("");
  const [tokenCopied, setTokenCopied] = useState(false);

  const [alertsView, setAlertsView] = useState<RunnerAlertsView | null>(null);
  const [runnerStatus, setRunnerStatus] = useState<RunnerRemoteStatus | null>(
    null,
  );
  const [alertChannel, setAlertChannel] = useState<"webhook" | "telegram">(
    "webhook",
  );
  const [alertWebhookUrl, setAlertWebhookUrl] = useState("");
  const [alertTelegramId, setAlertTelegramId] = useState("");
  const [alertMinUrgency, setAlertMinUrgency] = useState("85");

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [res, alerts, rStatus] = await Promise.all([
        getCloudStatus(core),
        getRunnerAlerts(core).catch(() => null),
        getRunnerStatus(core).catch(() => null),
      ]);
      setStatus(res);
      setCfg(res.config);
      if (res.entitlement.apiCallsPerMonth > 0) {
        setKeyLimit(String(res.entitlement.apiCallsPerMonth));
      }
      if (alerts) {
        setAlertsView(alerts);
        const first = alerts.targets[0];
        if (first) {
          setAlertChannel(
            first.channel === "telegram" ? "telegram" : "webhook",
          );
          if (first.webhookUrl) setAlertWebhookUrl(first.webhookUrl);
          if (first.telegramChatId) setAlertTelegramId(first.telegramChatId);
          setAlertMinUrgency(
            String(Math.round((first.minNewsUrgency || 0.85) * 100)),
          );
        }
      }
      if (rStatus) {
        setRunnerStatus(rStatus);
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load cloud settings"),
      );
    } finally {
      setLoading(false);
    }
  }, [core, t]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleSaveConfig(e: FormEvent) {
    e.preventDefault();
    if (!cfg) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await updateCloudConfig(core, cfg);
      setCfg(res.config);
      setStatus((prev) => (prev ? { ...prev, config: res.config } : prev));
      setNotice(t("Cloud service settings saved."));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to save cloud settings"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSyncRunner() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await syncCloudRunner(core, {
        pushRemote: Boolean(
          cfg?.cloudRunnerEnabled && status?.entitlement.features.cloudRunner,
        ),
      });
      setStatus((prev) => (prev ? { ...prev, lastSync: res.receipt } : prev));
      setNotice(
        `${res.receipt.taskCount} ${t("tasks synced")} (${res.receipt.mode === "remote_synced" ? t("Remote") : t("Staged locally")})`,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Cloud Runner sync failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleActivateEntitlement(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const parsed = JSON.parse(entJson) as Record<string, unknown>;
      const res = await activateCloudEntitlement(core, parsed);
      setStatus(res.status);
      setEntJson("");
      setEntOpen(false);
      setNotice(t("Signed entitlement activated."));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Invalid entitlement token"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleClearEntitlement() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await clearCloudEntitlement(core);
      setStatus(res);
      setNotice(t("Reverted to Free Self-Hosted."));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to clear entitlement"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateKey(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    setMintedToken("");
    try {
      const scopes = keyScope === "read_draft" ? ["read", "draft"] : ["read"];
      const res = await createCloudApiKey(core, {
        label: keyLabel.trim() || t("Developer API Key"),
        scopes,
        monthlyLimit: Number(keyLimit) || 5000,
      });
      setMintedToken(res.token);
      setKeyLabel("");
      await load();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to create API key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRevokeKey(id: string) {
    setBusy(true);
    setError("");
    try {
      await revokeCloudApiKey(core, id);
      await load();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to revoke API key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveAlert(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const urgency = Math.max(
        0.5,
        Math.min(0.99, (Number(alertMinUrgency) || 85) / 100),
      );
      await saveRunnerAlert(core, {
        channel: alertChannel,
        webhookUrl: alertChannel === "webhook" ? alertWebhookUrl.trim() : "",
        telegramChatId:
          alertChannel === "telegram" ? alertTelegramId.trim() : "",
        minNewsUrgency: urgency,
        enabled: true,
      });
      const refreshed = await getRunnerAlerts(core).catch(() => null);
      if (refreshed) setAlertsView(refreshed);
      setNotice(t("Wake-up alert saved."));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to save wake-up alert"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleTestAlert() {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await testRunnerAlert(
        core,
        alertsView?.targets[0]?.targetId || "",
      );
      const refreshed = await getRunnerAlerts(core).catch(() => null);
      if (refreshed) setAlertsView(refreshed);
      setNotice(
        res.delivered
          ? `${t("Test alert delivered")} (${res.summary})`
          : `${t("Test alert returned")} HTTP ${res.statusCode} (${res.summary})`,
      );
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Wake-up test alert failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  if (loading && !status) {
    return <p role="status">{t("Loading")}</p>;
  }

  return (
    <div className="cloud-settings-stack" data-testid="cloud-settings-panel">
      {error && (
        <div className="tsk-error" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="tsk-note" role="status">
          {notice}
        </div>
      )}

      {status && (
        <div className="settings-modal-card">
          <div className="settings-modal-row">
            <strong>{t("Plan & Fee Tier")}</strong>
            <span className="pill">
              <ShieldCheck size={12} aria-hidden="true" />{" "}
              {t(cloudTierLabel(status.entitlement.tier))}
            </span>
          </div>

          <dl className="settings-detail-kv cloud-kv-grid">
            <div>
              <dt>{t("Solana swap fee")}</dt>
              <dd className="mono">{formatFeeRateBps(status.solanaFeeBps)}</dd>
            </div>
            <div>
              <dt>{t("Hyperliquid fee")}</dt>
              <dd className="mono">
                {formatHyperliquidTenthsBps(status.hyperliquidFeeTenthsBps)}
              </dd>
            </div>
            <div>
              <dt>{t("WEN Mining fee")}</dt>
              <dd className="mono">0%</dd>
            </div>
            <div>
              <dt>{t("Payment rails")}</dt>
              <dd className="mono">Card · USDC · FCOD · xFCOD</dd>
            </div>
          </dl>

          <div className="agent-actions">
            <button
              type="button"
              className="secondary"
              onClick={() => setEntOpen((v) => !v)}
            >
              {t("Activate entitlement token")}
            </button>
            {status.entitlement.tier !== "free" && (
              <button
                type="button"
                className="secondary"
                disabled={busy}
                onClick={() => void handleClearEntitlement()}
              >
                {t("Revert to Free")}
              </button>
            )}
          </div>

          {entOpen && (
            <form
              className="cloud-ent-form"
              onSubmit={(e) => void handleActivateEntitlement(e)}
            >
              <label className="tsk-field">
                <span>{t("Signed entitlement JSON")}</span>
                <textarea
                  rows={3}
                  className="cloud-textarea mono"
                  value={entJson}
                  placeholder='{"tokenId":"...","tier":"pro","signatureHex":"..."}'
                  onChange={(e) => setEntJson(e.target.value)}
                />
              </label>
              <div className="agent-actions">
                <button
                  type="submit"
                  className="primary"
                  disabled={busy || !entJson.trim()}
                >
                  {t("Verify & activate")}
                </button>
              </div>
            </form>
          )}
        </div>
      )}

      {cfg && (
        <form
          className="settings-modal-card"
          onSubmit={(e) => void handleSaveConfig(e)}
        >
          <div className="settings-modal-row">
            <strong>{t("Cloud Runner & Managed Feeds")}</strong>
            <span className="pill">{t("Zero secrets")}</span>
          </div>

          <div className="cloud-check-grid">
            <label className="tsk-check">
              <input
                type="checkbox"
                checked={cfg.cloudRunnerEnabled}
                onChange={(e) =>
                  setCfg({ ...cfg, cloudRunnerEnabled: e.target.checked })
                }
              />
              <span>{t("Cloud Runner (24/7 relay)")}</span>
            </label>
            <label className="tsk-check">
              <input
                type="checkbox"
                checked={cfg.managedRpcEnabled}
                onChange={(e) =>
                  setCfg({ ...cfg, managedRpcEnabled: e.target.checked })
                }
              />
              <span>{t("Managed Fast-Lane RPC")}</span>
            </label>
            <label className="tsk-check">
              <input
                type="checkbox"
                checked={cfg.managedNewsEnabled}
                onChange={(e) =>
                  setCfg({ ...cfg, managedNewsEnabled: e.target.checked })
                }
              />
              <span>{t("Curated News Stream")}</span>
            </label>
            <label className="tsk-check">
              <input
                type="checkbox"
                checked={cfg.hostedMcpEnabled}
                onChange={(e) =>
                  setCfg({ ...cfg, hostedMcpEnabled: e.target.checked })
                }
              />
              <span>{t("Hosted MCP API")}</span>
            </label>
          </div>

          <div className="cloud-form-grid">
            <label className="tsk-field">
              <span>{t("API endpoint")}</span>
              <input
                type="url"
                value={cfg.apiBaseUrl}
                onChange={(e) => setCfg({ ...cfg, apiBaseUrl: e.target.value })}
              />
            </label>
            <label className="tsk-field">
              <span>{t("RPC endpoint")}</span>
              <input
                type="url"
                value={cfg.rpcBaseUrl}
                onChange={(e) => setCfg({ ...cfg, rpcBaseUrl: e.target.value })}
              />
            </label>
            <label className="tsk-field">
              <span>{t("MEV relay")}</span>
              <select
                value={cfg.mevRelayMode}
                onChange={(e) =>
                  setCfg({ ...cfg, mevRelayMode: e.target.value })
                }
              >
                <option value="standard">{t("Standard")}</option>
                <option value="jito_turbo">Jito Turbo</option>
                <option value="helius_sender">Helius Sender</option>
              </select>
            </label>
            <label className="tsk-field">
              <span>{t("Cloud region")}</span>
              <select
                value={cfg.cloudRunnerRegion}
                onChange={(e) =>
                  setCfg({ ...cfg, cloudRunnerRegion: e.target.value })
                }
              >
                <option value="us-east">US East</option>
                <option value="eu-central">EU Central</option>
                <option value="ap-northeast">AP Northeast</option>
              </select>
            </label>
          </div>

          {status?.lastSync && (
            <div className="cloud-sync-meta mono">
              {status.lastSync.taskCount} {t("tasks synced")} ·{" "}
              {status.lastSync.region} ·{" "}
              {status.lastSync.mode === "remote_synced"
                ? t("Remote")
                : t("Staged locally")}
            </div>
          )}

          <div className="agent-actions">
            <button type="submit" className="primary" disabled={busy}>
              {t("Save")}
            </button>
            <button
              type="button"
              className="secondary"
              disabled={busy}
              onClick={() => void handleSyncRunner()}
            >
              <RefreshCw size={13} aria-hidden="true" />
              <span>{t("Sync tasks to Cloud Runner")}</span>
            </button>
          </div>
        </form>
      )}

      <form
        className="settings-modal-card"
        onSubmit={(e) => void handleSaveAlert(e)}
      >
        <div className="settings-modal-row">
          <strong>
            <Bell size={13} aria-hidden="true" />{" "}
            {t("Cloud Runner Wake-Up Alerts")}
          </strong>
          <span className="pill mono">
            {alertsView?.targets.length ?? 0} {t("Active")}
          </span>
        </div>

        <div className="cloud-form-grid">
          <label className="tsk-field">
            <span>{t("Channel")}</span>
            <select
              value={alertChannel}
              onChange={(e) =>
                setAlertChannel(
                  e.target.value === "telegram" ? "telegram" : "webhook",
                )
              }
            >
              <option value="webhook">{t("Signed Webhook")}</option>
              <option value="telegram">Telegram</option>
            </select>
          </label>

          {alertChannel === "webhook" ? (
            <label className="tsk-field">
              <span>{t("Webhook URL")}</span>
              <input
                type="url"
                placeholder="https://your-host.example/api/v1/cloud/runner/wakeup"
                value={alertWebhookUrl}
                onChange={(e) => setAlertWebhookUrl(e.target.value)}
              />
            </label>
          ) : (
            <label className="tsk-field">
              <span>{t("Telegram Chat ID")}</span>
              <input
                type="text"
                placeholder="123456789"
                value={alertTelegramId}
                onChange={(e) => setAlertTelegramId(e.target.value)}
              />
            </label>
          )}

          <label className="tsk-field">
            <span>{t("Min News Urgency (%)")}</span>
            <input
              type="number"
              min="50"
              max="99"
              value={alertMinUrgency}
              onChange={(e) => setAlertMinUrgency(e.target.value)}
            />
          </label>
        </div>

        <div className="agent-actions">
          <button type="submit" className="primary" disabled={busy}>
            {t("Save Alert")}
          </button>
          <button
            type="button"
            className="secondary"
            disabled={busy}
            onClick={() => void handleTestAlert()}
          >
            <ArrowUpRight size={13} aria-hidden="true" />
            <span>{t("Send Test Alert")}</span>
          </button>
        </div>

        {(alertsView?.deliveries ?? []).length > 0 && (
          <div className="cloud-sync-meta mono">
            {(alertsView?.deliveries ?? [])
              .slice(0, 3)
              .map(
                (d) =>
                  `${d.kind} · HTTP ${d.statusCode} · ${d.delivered ? "OK" : d.summary}`,
              )
              .join("  |  ")}
          </div>
        )}

        {(runnerStatus?.recentTicks ?? []).length > 0 && (
          <div className="cloud-sync-meta mono">
            {`${t("Recent Cron ticks")}: ${runnerStatus!.recentTicks
              .slice(0, 3)
              .map((tk) => `${tk.dueTasks} due · ${tk.durationMs}ms`)
              .join(" · ")}`}
          </div>
        )}
      </form>

      <div className="settings-modal-card">
        <div className="settings-modal-row">
          <strong>{t("Developer REST & Hosted MCP Keys")}</strong>
          <span className="pill mono">{status?.apiKeys.length ?? 0}</span>
        </div>

        <form
          className="cloud-key-form"
          onSubmit={(e) => void handleCreateKey(e)}
        >
          <input
            type="text"
            aria-label={t("API key label")}
            placeholder={t("API key label")}
            value={keyLabel}
            onChange={(e) => setKeyLabel(e.target.value)}
          />
          <select
            aria-label={t("Key scope")}
            value={keyScope}
            onChange={(e) =>
              setKeyScope(e.target.value as "read" | "read_draft")
            }
          >
            <option value="read">{t("Read-only")}</option>
            <option value="read_draft">{t("Read & draft")}</option>
          </select>
          <input
            type="number"
            min="1"
            step="1"
            aria-label={t("Monthly call limit")}
            value={keyLimit}
            onChange={(e) => setKeyLimit(e.target.value)}
          />
          <button type="submit" className="primary" disabled={busy}>
            <KeyRound size={13} aria-hidden="true" />
            <span>{t("Create API key")}</span>
          </button>
        </form>

        {mintedToken && (
          <div className="settings-endpoint-row" role="status">
            <code className="mono">{mintedToken}</code>
            <button
              type="button"
              className="secondary"
              onClick={() => {
                void navigator.clipboard?.writeText(mintedToken);
                setTokenCopied(true);
                setTimeout(() => setTokenCopied(false), 1200);
              }}
            >
              {tokenCopied ? <Check size={13} /> : <Copy size={13} />}
              <span>{tokenCopied ? t("Copied") : t("Copy")}</span>
            </button>
          </div>
        )}

        {(status?.apiKeys ?? []).length === 0 ? (
          <p className="tsk-muted-empty">
            {t("No developer API keys issued yet.")}
          </p>
        ) : (
          <div className="f-table">
            {(status?.apiKeys ?? []).map((k) => (
              <div key={k.id} className="f-row cloud-key-row">
                <div className="cloud-key-main">
                  <strong>{k.label}</strong>
                  <span className="pill">{k.scopes.join(", ")}</span>
                  <span className="mono cloud-key-usage">
                    {k.callsMonth ?? 0} /{" "}
                    {k.monthlyLimit ? k.monthlyLimit.toLocaleString() : "∞"}
                  </span>
                </div>
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={`${t("Revoke")}: ${k.label}`}
                  disabled={busy}
                  onClick={() => void handleRevokeKey(k.id)}
                >
                  <Trash2 size={13} aria-hidden="true" />
                </button>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
