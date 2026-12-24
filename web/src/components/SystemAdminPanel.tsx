import { useCallback, useEffect, useState } from "react";
import { useCore } from "../core";
import {
  Activity,
  Database,
  Download,
  LockKeyhole,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Upload,
} from "../icons";
import {
  downloadSystemBackup,
  formatBackupAge,
  formatSystemBytes,
  formatSystemUptime,
  triggerBrowserDownload,
  type SystemAuditLogView,
  type SystemBackupStatus,
  type SystemDoctorView,
} from "../system-admin";
import { useUI } from "../ui-preferences";
import { SystemBackupRestoreModal } from "./SystemBackupRestoreModal";

export function SystemAdminPanel() {
  const { t } = useUI();
  const core = useCore();
  const [doctor, setDoctor] = useState<SystemDoctorView | null>(null);
  const [audit, setAudit] = useState<SystemAuditLogView | null>(null);
  const [backupStatus, setBackupStatus] = useState<SystemBackupStatus | null>(
    null,
  );
  const [loading, setLoading] = useState(false);
  const [zeroSecretsBusy, setZeroSecretsBusy] = useState(false);
  const [bundleBusy, setBundleBusy] = useState(false);
  const [modalMode, setModalMode] = useState<"backup" | "restore" | null>(null);
  const [statusMsg, setStatusMsg] = useState("");
  const [error, setError] = useState("");

  const refreshAll = useCallback(async () => {
    if (core.mode !== "ready") return;
    setLoading(true);
    setError("");
    try {
      const [docRes, audRes, bkRes] = await Promise.allSettled([
        core.request<SystemDoctorView>("system/doctor"),
        core.request<SystemAuditLogView>("system/audit-log?limit=50"),
        core.request<SystemBackupStatus>("system/backup/status"),
      ]);
      if (docRes.status === "fulfilled") {
        setDoctor(docRes.value);
      } else {
        setDoctor(null);
        setError(
          docRes.reason instanceof Error
            ? docRes.reason.message
            : t("System health check failed."),
        );
      }
      setAudit(audRes.status === "fulfilled" ? audRes.value : null);
      setBackupStatus(bkRes.status === "fulfilled" ? bkRes.value : null);
    } finally {
      setLoading(false);
    }
  }, [core, t]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    void refreshAll();
  }, [core.mode, refreshAll]);

  async function handleDownloadZeroSecrets() {
    setZeroSecretsBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const res = await downloadSystemBackup(core, { mode: "zero_secrets" });
      setStatusMsg(`${res.filename} (${formatSystemBytes(res.bytes)})`);
      void core
        .request<SystemAuditLogView>("system/audit-log?limit=50")
        .then(setAudit)
        .catch(() => {});
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Zero-secrets export failed."),
      );
    } finally {
      setZeroSecretsBusy(false);
    }
  }

  async function handleDownloadSupportBundle() {
    setBundleBusy(true);
    setError("");
    setStatusMsg("");
    try {
      const bundle = await core.request<Record<string, unknown>>(
        "system/support-bundle",
      );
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

  function freshnessBadgeText(st: SystemBackupStatus): string {
    if (!st.lastBackupAt) return t("Never backed up");
    if (st.walletsCreatedSince > 0) {
      return `${st.walletsCreatedSince} ${t("new wallets since backup")}`;
    }
    const age = formatBackupAge(st.lastBackupAt);
    return `${t("Last backup")}: ${age}`;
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
            <span>{t("Backup & restore")}</span>
          </strong>
          {backupStatus && (
            <span
              className={`pill ${backupStatus.staleWarning ? "sys-pill-warn" : "sys-pill-ok"}`}
              data-testid="system-backup-freshness"
            >
              {freshnessBadgeText(backupStatus)}
            </span>
          )}
        </div>
        <div className="sys-action-row">
          <button
            type="button"
            className="primary"
            data-testid="system-download-backup-btn"
            onClick={() => setModalMode("backup")}
          >
            <LockKeyhole size={13} aria-hidden="true" />
            <span>{t("Encrypted backup")}</span>
          </button>
          <button
            type="button"
            className="secondary"
            data-testid="system-restore-backup-btn"
            onClick={() => setModalMode("restore")}
          >
            <Upload size={13} aria-hidden="true" />
            <span>{t("Restore backup")}</span>
          </button>
          <button
            type="button"
            className="secondary"
            data-testid="system-download-zero-secrets-btn"
            disabled={zeroSecretsBusy}
            onClick={() => void handleDownloadZeroSecrets()}
          >
            <Download size={13} aria-hidden="true" />
            <span>{t("Zero-secrets export")}</span>
          </button>
          <button
            type="button"
            className="secondary"
            data-testid="system-download-support-btn"
            disabled={bundleBusy}
            onClick={() => void handleDownloadSupportBundle()}
          >
            <Download size={13} aria-hidden="true" />
            <span>{t("Support bundle")}</span>
          </button>
        </div>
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

      {modalMode && (
        <SystemBackupRestoreModal
          mode={modalMode}
          status={backupStatus}
          onClose={() => setModalMode(null)}
          onCompleted={(msg) => {
            setStatusMsg(msg);
            void refreshAll();
          }}
        />
      )}
    </>
  );
}
