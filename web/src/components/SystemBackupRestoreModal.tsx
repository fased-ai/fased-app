import { useState, type FormEvent } from "react";
import { useCore } from "../core";
import {
  Check,
  Copy,
  Download,
  KeyRound,
  LockKeyhole,
  RotateCcw,
  ShieldCheck,
  Upload,
} from "../icons";
import {
  downloadSystemBackup,
  formatSystemBytes,
  restoreSystemBackupFile,
  verifySystemBackupFile,
  type RecoveryKeyResponse,
  type SystemBackupStatus,
  type SystemBackupVerifyResult,
} from "../system-admin";
import { useUI } from "../ui-preferences";
import { Dialog } from "./shared";
import { StepUpModal } from "./wallets/StepUpModal";
import { useWalletStepUp } from "./wallets/useWalletStepUp";

export function SystemBackupRestoreModal({
  mode,
  status,
  claimCode,
  onClose,
  onCompleted,
}: {
  mode: "backup" | "restore";
  status?: SystemBackupStatus | null;
  claimCode?: string;
  onClose: () => void;
  onCompleted?: (message: string) => void;
}) {
  const { t } = useUI();
  const core = useCore();

  // Backup state
  const [passphrase, setPassphrase] = useState("");
  const [confirmPassphrase, setConfirmPassphrase] = useState("");
  const [recoveryKey, setRecoveryKey] = useState<RecoveryKeyResponse | null>(
    null,
  );
  const [recoverySaved, setRecoverySaved] = useState(false);
  const [copied, setCopied] = useState(false);
  const [includeCustody, setIncludeCustody] = useState(
    status ? status.custodyAvailable : true,
  );
  const [excludeVaultKeys, setExcludeVaultKeys] = useState(false);
  const [includeMarketData, setIncludeMarketData] = useState(false);

  // Restore state
  const [file, setFile] = useState<File | null>(null);
  const [restorePass, setRestorePass] = useState("");
  const [verified, setVerified] = useState<SystemBackupVerifyResult | null>(
    null,
  );

  // Shared state
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const stepUp = useWalletStepUp({
    core,
    ownerPasswordSet: core.passwordAvailable,
    setBusy,
    setError,
    t,
  });

  async function handleGenerateRecoveryKey() {
    setBusy(true);
    setError("");
    try {
      const res = await core.request<RecoveryKeyResponse>(
        "system/backup/recovery-key",
        "POST",
      );
      setRecoveryKey(res);
      setRecoverySaved(false);
      setPassphrase("");
      setConfirmPassphrase("");
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not generate key."),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleCopyRecoveryKey() {
    if (!recoveryKey) return;
    try {
      await navigator.clipboard.writeText(recoveryKey.recoveryKey);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setError(t("Copy failed."));
    }
  }

  async function handleSubmitBackup(event: FormEvent) {
    event.preventDefault();
    setError("");
    const effectivePass = recoveryKey ? recoveryKey.recoveryKey : passphrase;
    if (effectivePass.length < 12) {
      setError(t("Passphrase must be at least 12 characters."));
      return;
    }
    if (!recoveryKey && passphrase !== confirmPassphrase) {
      setError(t("Passphrases do not match."));
      return;
    }
    if (recoveryKey && !recoverySaved) {
      setError(t("Confirm you saved the recovery key offline."));
      return;
    }

    setBusy(true);
    try {
      const ok = await stepUp.runWithStepUp(
        "system-backup",
        "*",
        async (stepUpToken) => {
          const result = await downloadSystemBackup(core, {
            mode: "full",
            stepUpToken,
            passphrase: effectivePass,
            includeCustody,
            excludeVaultKeys: includeCustody && excludeVaultKeys,
            includeMarketData,
          });
          setPassphrase("");
          setConfirmPassphrase("");
          setRecoveryKey(null);
          onCompleted?.(
            `${result.filename} (${formatSystemBytes(result.bytes)})`,
          );
          onClose();
        },
        undefined,
        undefined,
        [
          {
            label: t("Mode"),
            value: includeCustody
              ? t("Encrypted full backup")
              : t("Encrypted app backup"),
          },
        ],
      );
      if (!ok) return;
    } catch (err) {
      setError(err instanceof Error ? err.message : t("State backup failed."));
    } finally {
      setBusy(false);
    }
  }

  async function handleVerifyRestore(event: FormEvent) {
    event.preventDefault();
    setError("");
    if (!file) {
      setError(t("Select a .fasedbackup file."));
      return;
    }
    if (!restorePass.trim()) {
      setError(t("Enter backup passphrase or 24-word recovery key."));
      return;
    }
    setBusy(true);
    try {
      const result = await verifySystemBackupFile(
        core,
        file,
        restorePass,
        claimCode,
      );
      setVerified(result);
    } catch (err) {
      setVerified(null);
      setError(
        err instanceof Error ? err.message : t("Backup verification failed."),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleApplyRestore() {
    if (!file || !verified) return;
    setError("");
    setBusy(true);
    try {
      const doRestore = async (stepUpToken?: string) => {
        await restoreSystemBackupFile(core, file, restorePass, {
          stepUpToken,
          claimCode,
        });
        setRestorePass("");
        onCompleted?.(t("Backup restored."));
        window.location.reload();
      };

      if (core.mode === "ready") {
        const ok = await stepUp.runWithStepUp(
          "system-restore",
          "*",
          doRestore,
          undefined,
          undefined,
          [
            {
              label: t("Archive"),
              value: file.name || "fased-backup.fasedbackup",
              mono: true,
            },
            {
              label: t("Databases"),
              value: String(verified.databaseCount),
              mono: true,
            },
          ],
        );
        if (!ok) return;
      } else {
        await doRestore();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Backup restore failed."),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Dialog
        title={
          mode === "backup" ? t("Encrypted backup") : t("Restore from backup")
        }
        onClose={onClose}
        className="sys-backup-modal"
      >
        {mode === "backup" ? (
          <form
            className="sys-backup-form"
            data-testid="system-backup-modal-form"
            onSubmit={(e) => void handleSubmitBackup(e)}
          >
            {recoveryKey ? (
              <div
                className="sys-recovery-box"
                data-testid="system-recovery-key-box"
              >
                <div className="settings-modal-row">
                  <strong className="sys-card-title">
                    <KeyRound size={13} aria-hidden="true" />
                    <span>{t("24-word recovery key")}</span>
                  </strong>
                  <div className="sys-action-row">
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => void handleCopyRecoveryKey()}
                    >
                      {copied ? (
                        <Check size={12} aria-hidden="true" />
                      ) : (
                        <Copy size={12} aria-hidden="true" />
                      )}
                      <span>{copied ? t("Copied") : t("Copy")}</span>
                    </button>
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => window.print()}
                    >
                      <span>{t("Print")}</span>
                    </button>
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => {
                        setRecoveryKey(null);
                        setRecoverySaved(false);
                      }}
                    >
                      <span>{t("Use passphrase")}</span>
                    </button>
                  </div>
                </div>
                <ol className="sys-recovery-grid">
                  {recoveryKey.words.map((word, idx) => (
                    <li key={`${idx}-${word}`} className="mono">
                      <span className="subtle">{idx + 1}.</span> {word}
                    </li>
                  ))}
                </ol>
                <label className="sys-check-row">
                  <input
                    type="checkbox"
                    checked={recoverySaved}
                    data-testid="system-recovery-saved-checkbox"
                    onChange={(e) => setRecoverySaved(e.target.checked)}
                  />
                  <span>{t("I saved this recovery key offline")}</span>
                </label>
              </div>
            ) : (
              <div className="sys-field-stack">
                <div className="settings-modal-row">
                  <label htmlFor="sys-backup-passphrase">
                    {t("Backup passphrase")}
                  </label>
                  <button
                    type="button"
                    className="secondary"
                    data-testid="system-generate-recovery-key-btn"
                    disabled={busy}
                    onClick={() => void handleGenerateRecoveryKey()}
                  >
                    <KeyRound size={12} aria-hidden="true" />
                    <span>{t("Generate 24-word key")}</span>
                  </button>
                </div>
                <input
                  id="sys-backup-passphrase"
                  type="password"
                  autoComplete="new-password"
                  minLength={12}
                  maxLength={1024}
                  placeholder={t("At least 12 characters")}
                  value={passphrase}
                  onChange={(e) => {
                    setPassphrase(e.target.value);
                    setError("");
                  }}
                />
                <label htmlFor="sys-backup-passphrase-confirm">
                  {t("Confirm passphrase")}
                </label>
                <input
                  id="sys-backup-passphrase-confirm"
                  type="password"
                  autoComplete="new-password"
                  minLength={12}
                  maxLength={1024}
                  value={confirmPassphrase}
                  onChange={(e) => {
                    setConfirmPassphrase(e.target.value);
                    setError("");
                  }}
                />
              </div>
            )}

            <div className="sys-check-stack">
              <label className="sys-check-row">
                <input
                  type="checkbox"
                  checked={includeCustody}
                  disabled={status ? !status.custodyAvailable : false}
                  onChange={(e) => setIncludeCustody(e.target.checked)}
                />
                <span>{t("Include custody wallets & keys")}</span>
              </label>
              {includeCustody && (
                <label className="sys-check-row sys-check-indent">
                  <input
                    type="checkbox"
                    checked={excludeVaultKeys}
                    onChange={(e) => setExcludeVaultKeys(e.target.checked)}
                  />
                  <span>{t("Exclude cold Vault private keys")}</span>
                </label>
              )}
              <label className="sys-check-row">
                <input
                  type="checkbox"
                  checked={includeMarketData}
                  onChange={(e) => setIncludeMarketData(e.target.checked)}
                />
                <span>
                  {t("Include candle history")}
                  {status && status.marketDataBytes > 0
                    ? ` (${formatSystemBytes(status.marketDataBytes)})`
                    : ""}
                </span>
              </label>
            </div>

            {error && (
              <p className="tsk-error" role="alert">
                {error}
              </p>
            )}

            <div className="sys-modal-footer">
              <button
                type="button"
                className="secondary"
                disabled={busy}
                onClick={onClose}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="primary"
                data-testid="system-confirm-backup-btn"
                disabled={busy}
              >
                <Download size={13} aria-hidden="true" />
                <span>
                  {busy ? t("Encrypting…") : t("Download encrypted backup")}
                </span>
              </button>
            </div>
          </form>
        ) : (
          <div
            className="sys-backup-form"
            data-testid="system-restore-modal-body"
          >
            <form
              className="sys-field-stack"
              onSubmit={(e) => void handleVerifyRestore(e)}
            >
              <label htmlFor="sys-restore-file">{t("Backup file")}</label>
              <input
                id="sys-restore-file"
                type="file"
                accept=".fasedbackup,application/octet-stream"
                data-testid="system-restore-file-input"
                onChange={(e) => {
                  const chosen = e.target.files?.[0] ?? null;
                  setFile(chosen);
                  setVerified(null);
                  setError("");
                }}
              />
              <label htmlFor="sys-restore-passphrase">
                {t("Passphrase or 24-word recovery key")}
              </label>
              <input
                id="sys-restore-passphrase"
                type="password"
                autoComplete="off"
                data-testid="system-restore-passphrase-input"
                value={restorePass}
                onChange={(e) => {
                  setRestorePass(e.target.value);
                  setVerified(null);
                  setError("");
                }}
              />
              {!verified && (
                <div className="sys-modal-footer">
                  <button
                    type="button"
                    className="secondary"
                    disabled={busy}
                    onClick={onClose}
                  >
                    {t("Cancel")}
                  </button>
                  <button
                    type="submit"
                    className="primary"
                    data-testid="system-verify-backup-btn"
                    disabled={busy || !file || !restorePass}
                  >
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>{busy ? t("Verifying…") : t("Verify backup")}</span>
                  </button>
                </div>
              )}
            </form>

            {verified && (
              <div
                className="sys-verify-summary"
                data-testid="system-restore-verify-summary"
              >
                <div className="settings-modal-row">
                  <strong className="sys-card-title">
                    <LockKeyhole size={13} aria-hidden="true" />
                    <span>{t("Verified backup")}</span>
                  </strong>
                  <span className="pill sys-pill-ok mono">
                    {verified.format}
                  </span>
                </div>
                <dl className="settings-detail-kv">
                  <div>
                    <dt>{t("Version")}</dt>
                    <dd className="mono">{verified.version || "—"}</dd>
                  </div>
                  <div>
                    <dt>{t("Databases")}</dt>
                    <dd className="mono">{verified.databaseCount}</dd>
                  </div>
                  <div>
                    <dt>{t("App keys")}</dt>
                    <dd className="mono">{verified.appDekCount}</dd>
                  </div>
                  <div>
                    <dt>{t("Files")}</dt>
                    <dd className="mono">{verified.fileCount}</dd>
                  </div>
                  {verified.custodyMeta && (
                    <>
                      <div>
                        <dt>{t("Solana wallets")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.solanaWallets}
                        </dd>
                      </div>
                      <div>
                        <dt>{t("EVM wallets")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.evmWallets}
                        </dd>
                      </div>
                      <div>
                        <dt>{t("Hyperliquid keys")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.hyperliquidKeys}
                        </dd>
                      </div>
                    </>
                  )}
                </dl>
                {verified.warnings && verified.warnings.length > 0 && (
                  <ul className="sys-warnings-list" role="status">
                    {verified.warnings.map((w, idx) => (
                      <li key={idx}>{w}</li>
                    ))}
                  </ul>
                )}
                <div className="sys-modal-footer">
                  <button
                    type="button"
                    className="secondary"
                    disabled={busy}
                    onClick={() => setVerified(null)}
                  >
                    <RotateCcw size={12} aria-hidden="true" />
                    <span>{t("Change file")}</span>
                  </button>
                  <button
                    type="button"
                    className="primary"
                    data-testid="system-apply-restore-btn"
                    disabled={busy}
                    onClick={() => void handleApplyRestore()}
                  >
                    <Upload size={13} aria-hidden="true" />
                    <span>
                      {busy ? t("Restoring…") : t("Restore & re-seal keys")}
                    </span>
                  </button>
                </div>
              </div>
            )}

            {error && (
              <p className="tsk-error" role="alert">
                {error}
              </p>
            )}
          </div>
        )}
      </Dialog>

      <StepUpModal
        mode={stepUp.stepUpMode}
        busy={busy}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        error={stepUp.stepUpError}
        securityPosture={null}
        passkeyEnabled={Boolean(status?.passkeyEnabled)}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        onPasswordChange={stepUp.setStepUpPassword}
        onConfirmPasswordChange={stepUp.setStepUpPasswordConfirm}
        onSubmit={stepUp.handleSubmitStepUp}
        onSubmitPasskey={stepUp.handleSubmitPasskeyStepUp}
        onClose={stepUp.closeStepUpModal}
        t={t}
      />
    </>
  );
}
