import { useCallback, useEffect, useState } from "react";
import { useCore } from "../core";
import {
  Activity,
  Database,
  Download,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
} from "../icons";
import {
  decodeBase64ToBytes,
  fetchSupportBundle,
  fetchSystemAuditLog,
  fetchSystemDoctor,
  formatSystemBytes,
  formatSystemUptime,
  requestSystemBackup,
  triggerBrowserDownload,
  type SystemAuditLogView,
  type SystemDoctorView,
} from "../system-admin";
import { useUI } from "../ui-preferences";

export function SystemAdminPanel() {
  const { t } = useUI();
  const core = useCore();
  const [doctor, setDoctor] = useState<SystemDoctorView | null>(null);
  const [audit, setAudit] = useState<SystemAuditLogView | null>(null);
  const [loading, setLoading] = useState(false);
  const [backupBusy, setBackupBusy] = useState(false);
  const [bundleBusy, setBundleBusy] = useState(false);
  const [statusMsg, setStatusMsg] = useState("");
  const [error, setError] = useState("");

  const refreshAll = useCallback(async () => {
    if (core.mode !== "ready") return;
    setLoading(true);
    setError("");
    try {
      const [docRes, audRes] = await Promise.allSettled([
        fetchSystemDoctor(core),
        fetchSystemAuditLog(core, 50),
      ]);
      if (docRes.status === "fulfilled") {
        setDoctor(docRes.value);
      } else {
        setError(
          docRes.reason instanceof Error
            ? docRes.reason.message
            : t("System health check failed."),
        );
      }
      if (audRes.status === "fulfilled") {
        setAudit(audRes.value);
      }
    } finally {
      setLoading(false);
    }
  }, [core, t]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    void refreshAll();
  }, [core.mode, refreshAll]);

  async function handleDownloadBackup() {
    setBackupBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const env = await requestSystemBackup(core);
      const bytes = decodeBase64ToBytes(env.contentBase64);
      const blob = new Blob([bytes], { type: "application/gzip" });
      triggerBrowserDownload(blob, env.filename || "fased-state-backup.tar.gz");
      setStatusMsg(`${env.filename} (${formatSystemBytes(env.bytes)})`);
      void fetchSystemAuditLog(core, 50)
        .then(setAudit)
        .catch(() => {});
    } catch (err) {
      setError(err instanceof Error ? err.message : t("State backup failed."));
    } finally {
      setBackupBusy(false);
    }
  }

  async function handleDownloadSupportBundle() {
    setBundleBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const bundle = await fetchSupportBundle(core);
      const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
      const filename = `fased-support-${stamp}.json`;
      const blob = new Blob([JSON.stringify(bundle, null, 2) + "\n"], {
        type: "application/json",
      });
      triggerBrowserDownload(blob, filename);
      setStatusMsg(filename);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Support bundle export failed."),
      );
    } finally {
      setBundleBusy(false);
    }
  }

  return (
    <>
      <div className="settings-modal-card" data-testid="system-doctor-card">
        <div className="settings-modal-row">
          <strong className="sys-card-title">
            <Activity size={13} aria-hidden="true" />
            <span>{t("System health")}</span>
          </strong>
          <div className="mcp-connect-badges">
            {doctor && (
              <span
                className={`pill ${doctor.healthy ? "sys-pill-ok" : "sys-pill-warn"}`}
              >
                {doctor.healthy ? t("Healthy") : t("Needs attention")}
              </span>
            )}
            <button
              type="button"
              className="secondary"
              disabled={loading}
              onClick={() => void refreshAll()}
            >
              <RefreshCw size={12} aria-hidden="true" />
              <span>{t("Run check")}</span>
            </button>
          </div>
        </div>

        {error && (
          <p className="tsk-error" role="alert">
            {error}
          </p>
        )}

        {doctor && (
          <>
            <dl className="settings-detail-kv">
              <div>
                <dt>{t("Version")}</dt>
                <dd className="mono">{doctor.version}</dd>
              </div>
              <div>
                <dt>{t("Platform")}</dt>
                <dd className="mono">{`${doctor.os}/${doctor.arch}`}</dd>
              </div>
              <div>
                <dt>{t("Uptime")}</dt>
                <dd className="mono">{formatSystemUptime(doctor.uptimeSec)}</dd>
              </div>
              <div>
                <dt>{t("Disk free")}</dt>
                <dd className="mono">
                  {doctor.diskFreeBytes
                    ? formatSystemBytes(doctor.diskFreeBytes)
                    : "—"}
                </dd>
              </div>
              <div>
                <dt>{t("Signer")}</dt>
                <dd className="mono">
                  {doctor.signer.connected
                    ? doctor.signer.locked
                      ? t("Locked")
                      : t("Connected")
                    : t("Offline")}
                </dd>
              </div>
            </dl>

            {doctor.warnings && doctor.warnings.length > 0 && (
              <ul className="sys-warnings-list" role="status">
                {doctor.warnings.map((w, i) => (
                  <li key={i}>{w}</li>
                ))}
              </ul>
            )}

            {doctor.databases.length > 0 && (
              <div className="sys-db-table" aria-label={t("Databases")}>
                <div className="sys-db-head">
                  <span>{t("Database")}</span>
                  <span>{t("Size")}</span>
                  <span>{t("WAL")}</span>
                  <span>{t("Status")}</span>
                </div>
                {doctor.databases
                  .filter((d) => d.exists)
                  .map((db) => (
                    <div key={db.name} className="sys-db-row">
                      <span className="mono">{db.name}</span>
                      <span className="mono">
                        {formatSystemBytes(db.bytes)}
                      </span>
                      <span className="mono">
                        {formatSystemBytes(db.walBytes)}
                      </span>
                      <span
                        className={
                          db.healthy ? "sys-status-ok" : "sys-status-warn"
                        }
                      >
                        {db.healthy ? "ok" : db.quickCheck || "error"}
                      </span>
                    </div>
                  ))}
              </div>
            )}
          </>
        )}
      </div>

      <div className="settings-modal-card" data-testid="system-backup-card">
        <div className="settings-modal-row">
          <strong className="sys-card-title">
            <Database size={13} aria-hidden="true" />
            <span>{t("Backup & diagnostics")}</span>
          </strong>
          <span className="pill">{t("Zero secrets")}</span>
        </div>
        <div className="sys-action-row">
          <button
            type="button"
            className="primary"
            data-testid="system-download-backup-btn"
            disabled={backupBusy}
            onClick={() => void handleDownloadBackup()}
          >
            <Download size={13} aria-hidden="true" />
            <span>{t("Download state backup")}</span>
          </button>
          <button
            type="button"
            className="secondary"
            data-testid="system-download-support-btn"
            disabled={bundleBusy}
            onClick={() => void handleDownloadSupportBundle()}
          >
            <Download size={13} aria-hidden="true" />
            <span>{t("Download support bundle")}</span>
          </button>
        </div>
        <p className="subtle sys-note">
          {t(
            "Wallet keys are excluded from state backups. Export encrypted wallet recovery files in Wallets.",
          )}
        </p>
        {statusMsg && (
          <p className="subtle mono" role="status">
            {statusMsg}
          </p>
        )}
      </div>

      <div className="settings-modal-card" data-testid="system-audit-card">
        <div className="settings-modal-row">
          <strong className="sys-card-title">
            {audit?.chainValid === false ? (
              <ShieldAlert size={13} aria-hidden="true" />
            ) : (
              <ShieldCheck size={13} aria-hidden="true" />
            )}
            <span>{t("Security audit log")}</span>
          </strong>
          {audit && (
            <div className="mcp-connect-badges">
              <span
                className={`pill ${audit.chainValid ? "sys-pill-ok" : "sys-pill-warn"}`}
                data-testid="system-audit-chain-badge"
              >
                {audit.chainValid ? t("Chain verified") : t("Chain error")}
              </span>
              <span className="pill mono">{audit.totalEntries}</span>
            </div>
          )}
        </div>

        {audit && audit.entries.length === 0 && (
          <p className="subtle">{t("No audit events recorded yet.")}</p>
        )}
        {audit && audit.entries.length > 0 && (
          <div className="sys-audit-list">
            {audit.entries.map((entry) => (
              <div key={entry.id} className="sys-audit-row">
                <span className="mono sys-audit-time">
                  {new Date(entry.createdAt * 1000).toLocaleTimeString()}
                </span>
                <span className="mono sys-audit-event">{entry.eventType}</span>
                <span
                  className={
                    entry.outcome === "denied" || entry.outcome === "error"
                      ? "sys-status-warn"
                      : "sys-status-ok"
                  }
                >
                  {entry.outcome}
                </span>
              </div>
            ))}
          </div>
        )}
      </div>
    </>
  );
}
